// Package analyze turns samples into summary statistics and bottleneck flags.
package analyze

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
)

// Threshold is the percentage at which CPU, traffic and storage are flagged.
const Threshold = 80.0

// SpikeFactor: a bucket whose p95 exceeds this multiple of the median p95 is a spike.
const SpikeFactor = 3.0

// Stats summarizes a set of samples.
type Stats struct {
	Count         int
	Avg, P95, Max float64
}

// Compute returns count, mean, nearest-rank 95th percentile and maximum.
func Compute(samples []hetzner.Sample) Stats {
	if len(samples) == 0 {
		return Stats{}
	}
	v := make([]float64, len(samples))
	sum := 0.0
	for i, s := range samples {
		v[i] = s.Value
		sum += s.Value
	}
	slices.Sort(v)
	idx := int(math.Ceil(0.95*float64(len(v)))) - 1
	return Stats{Count: len(v), Avg: sum / float64(len(v)), P95: v[max(idx, 0)], Max: v[len(v)-1]}
}

// NormalizeCPU converts Hetzner's per-vCPU percent (100 = one core) to percent
// of the whole server. It returns a new slice.
func NormalizeCPU(samples []hetzner.Sample, cores int) []hetzner.Sample {
	if cores <= 0 {
		cores = 1
	}
	out := make([]hetzner.Sample, len(samples))
	for i, s := range samples {
		out[i] = hetzner.Sample{TS: s.TS, Value: s.Value / float64(cores)}
	}
	return out
}

// Bucket is the stats of one time slot.
type Bucket struct {
	Start time.Time
	Stats Stats
}

// BucketBy groups samples into slots of size. Slots of a day or longer start at
// local midnight in loc. Samples must be sorted by time.
func BucketBy(samples []hetzner.Sample, size time.Duration, loc *time.Location) []Bucket {
	if loc == nil {
		loc = time.UTC
	}
	start := func(ts time.Time) time.Time {
		t := ts.In(loc)
		if size >= 24*time.Hour {
			return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
		}
		return t.Truncate(size)
	}
	var out []Bucket
	var cur []hetzner.Sample
	var curStart time.Time
	flush := func() {
		if len(cur) > 0 {
			out = append(out, Bucket{Start: curStart, Stats: Compute(cur)})
		}
	}
	for _, s := range samples {
		b := start(s.TS)
		if len(cur) == 0 || !b.Equal(curStart) {
			flush()
			cur, curStart = nil, b
		}
		cur = append(cur, s)
	}
	flush()
	return out
}

// Flag is one bottleneck signal.
type Flag struct {
	Resource string `json:"resource"`
	Metric   string `json:"metric"`
	Reason   string `json:"reason"`
}

// CPUFlag flags normalized CPU whose p95 is at or above Threshold.
func CPUFlag(resource string, s Stats) *Flag {
	if s.Count == 0 || s.P95 < Threshold {
		return nil
	}
	return &Flag{Resource: resource, Metric: "cpu", Reason: fmt.Sprintf("cpu p95 %.1f%% ≥ %.0f%%", s.P95, Threshold)}
}

// RatioFlag flags used/total at or above Threshold percent.
func RatioFlag(resource, metric string, used, total float64) *Flag {
	if total <= 0 {
		return nil
	}
	pct := used / total * 100
	if pct < Threshold {
		return nil
	}
	return &Flag{Resource: resource, Metric: metric, Reason: fmt.Sprintf("%s at %.0f%% of capacity (≥ %.0f%%)", metric, pct, Threshold)}
}

// SpikeFlags flags buckets whose p95 is above SpikeFactor × the median of all
// buckets' p95.
func SpikeFlags(resource, metric string, buckets []Bucket) []Flag {
	if len(buckets) == 0 {
		return nil
	}
	p := make([]float64, len(buckets))
	for i, b := range buckets {
		p[i] = b.Stats.P95
	}
	slices.Sort(p)
	median := p[len(p)/2]
	if len(p)%2 == 0 {
		median = (p[len(p)/2-1] + p[len(p)/2]) / 2
	}
	if median <= 0 {
		return nil
	}
	var out []Flag
	for _, b := range buckets {
		if b.Stats.P95 > SpikeFactor*median {
			out = append(out, Flag{Resource: resource, Metric: metric, Reason: fmt.Sprintf(
				"%s %s: p95 %.3g is %.1f× the range median %.3g",
				b.Start.Format("2006-01-02 15:04"), metric, b.Stats.P95, b.Stats.P95/median, median)})
		}
	}
	return out
}
