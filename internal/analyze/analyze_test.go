package analyze

import (
	"strings"
	"testing"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
)

func vals(vs ...float64) []hetzner.Sample {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	out := make([]hetzner.Sample, len(vs))
	for i, v := range vs {
		out[i] = hetzner.Sample{TS: base.Add(time.Duration(i) * time.Minute), Value: v}
	}
	return out
}

func TestComputeP95(t *testing.T) {
	var in []float64
	for i := 100; i >= 1; i-- { // unsorted input
		in = append(in, float64(i))
	}
	s := Compute(vals(in...))
	if s.Count != 100 || s.P95 != 95 || s.Avg != 50.5 || s.Max != 100 {
		t.Fatalf("Compute = %+v", s)
	}
	if e := Compute(nil); e.Count != 0 || e.Max != 0 {
		t.Fatalf("empty = %+v", e)
	}
	if one := Compute(vals(7)); one.P95 != 7 || one.Avg != 7 {
		t.Fatalf("single = %+v", one)
	}
}

func TestNormalizeCPU(t *testing.T) {
	if got := NormalizeCPU(vals(200), 4); got[0].Value != 50 {
		t.Fatalf("200 on 4 cores = %v, want 50", got[0].Value)
	}
	if got := NormalizeCPU(vals(80), 0); got[0].Value != 80 {
		t.Fatalf("cores 0 = %v, want unchanged 80", got[0].Value)
	}
	in := vals(100)
	NormalizeCPU(in, 2)
	if in[0].Value != 100 {
		t.Fatal("NormalizeCPU must not modify its input")
	}
}

func TestBucketByDayLocal(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	a := time.Date(2026, 12, 1, 23, 30, 0, 0, berlin)
	b := time.Date(2026, 12, 2, 0, 30, 0, 0, berlin)
	got := BucketBy([]hetzner.Sample{{TS: a.UTC(), Value: 1}, {TS: b.UTC(), Value: 3}}, 24*time.Hour, berlin)
	if len(got) != 2 {
		t.Fatalf("buckets = %+v, want 2", got)
	}
	if !got[0].Start.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, berlin)) || got[1].Stats.Max != 3 {
		t.Fatalf("buckets = %+v", got)
	}
}

func TestBucketByHour(t *testing.T) {
	got := BucketBy(vals(1, 2, 3), time.Hour, time.UTC)
	if len(got) != 1 || got[0].Stats.Count != 3 {
		t.Fatalf("hour buckets = %+v", got)
	}
}

func TestCPUFlag(t *testing.T) {
	f := CPUFlag("web-1", Stats{Count: 1, P95: 80})
	if f == nil || f.Resource != "web-1" || f.Metric != "cpu" || !strings.Contains(f.Reason, "80.0%") {
		t.Fatalf("CPUFlag(80) = %+v", f)
	}
	if f := CPUFlag("web-1", Stats{Count: 1, P95: 79.9}); f != nil {
		t.Fatalf("CPUFlag(79.9) = %+v, want nil", f)
	}
	if f := CPUFlag("web-1", Stats{}); f != nil {
		t.Fatalf("no samples flagged: %+v", f)
	}
}

func TestStorageFlag(t *testing.T) {
	f := StorageFlag("backup", 850e9, 1000e9)
	if f == nil || f.Reason != "storage box 85% full (850.0 GB of 1.0 TB; flagged from 80%)" {
		t.Fatalf("850/1000 = %+v", f)
	}
	if f := StorageFlag("box", 79, 100); f != nil {
		t.Fatalf("79/100 = %+v", f)
	}
	if f := StorageFlag("box", 10, 0); f != nil {
		t.Fatalf("10/0 = %+v", f)
	}
}

func TestTrafficFlag(t *testing.T) {
	f := TrafficFlag("web-1", 17e12, 20e12)
	want := "outgoing traffic this billing month 17.0 TB = 85% of the 20.0 TB included (flagged from 80%; more is billed extra)"
	if f == nil || f.Metric != "traffic" || f.Reason != want {
		t.Fatalf("TrafficFlag = %+v\nwant reason %q", f, want)
	}
	if f := TrafficFlag("web-1", 1e12, 20e12); f != nil {
		t.Fatalf("5%% flagged: %+v", f)
	}
}

func TestSpikeFlags(t *testing.T) {
	mk := func(p95s ...float64) []Bucket {
		var out []Bucket
		for i, p := range p95s {
			out = append(out, Bucket{Start: time.Date(2026, 12, 1+i, 0, 0, 0, 0, time.UTC), Stats: Stats{Count: 1, P95: p}})
		}
		return out
	}
	got := SpikeFlags("web-1", "disk.0.bandwidth.write", mk(10, 10, 10, 40))
	if len(got) != 1 || !strings.Contains(got[0].Reason, "2026-12-04") {
		t.Fatalf("SpikeFlags = %+v", got)
	}
	if got := SpikeFlags("web-1", "x", mk(0, 0, 0)); len(got) != 0 {
		t.Fatalf("all zero = %+v", got)
	}
	if got := SpikeFlags("web-1", "x", mk(10, 30)); len(got) != 0 {
		t.Fatalf("30 is not > 3×median: %+v", got)
	}
}
