package cli

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
	"github.com/michaelklapper/hcloud-metrics/internal/store"
)

func noAPI(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("history must not call Hetzner: %s", r.URL)
	}
}

// dec returns 2026-12-<d> at 12:00 UTC (midday, so the local day is the same
// in any time zone within ±11h).
func dec(d int) time.Time { return time.Date(2026, 12, d, 12, 0, 0, 0, time.UTC) }

func seed(t *testing.T, env *Env, fn func(st *store.Store)) {
	t.Helper()
	st, err := store.Open(filepath.Join(env.Home, "metrics.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fn(st)
}

// hourly returns one sample per hour for the day of ts with value v.
func hourly(ts time.Time, v float64) []hetzner.Sample {
	var out []hetzner.Sample
	for h := -6; h < 6; h++ {
		out = append(out, hetzner.Sample{TS: ts.Add(time.Duration(h) * time.Hour), Value: v})
	}
	return out
}

func TestHistorySpansRotation(t *testing.T) {
	env := testEnv(t, noAPI(t))
	register(t, env, "myapp-staging", "t")
	seed(t, env, func(st *store.Store) {
		a := hetzner.Server{ID: 1, Name: "myapp-staging-1", Cores: 2}
		b := hetzner.Server{ID: 2, Name: "myapp-staging-1", Cores: 4}
		st.UpsertServers("myapp-staging", []hetzner.Server{a}, dec(12))
		st.UpsertServers("myapp-staging", []hetzner.Server{a, b}, dec(14))
		st.MarkDeleted("myapp-staging", []int64{2}, dec(14))
		st.UpsertServers("myapp-staging", []hetzner.Server{b}, dec(16))
		for d := 12; d <= 14; d++ {
			st.InsertSeries("myapp-staging", 1, hetzner.Series{"cpu": hourly(dec(d), 100)})
		}
		for d := 14; d <= 16; d++ {
			st.InsertSeries("myapp-staging", 2, hetzner.Series{"cpu": hourly(dec(d), 100)})
		}
	})
	out, _, err := run(t, env, "", "history", "myapp-staging", "--since", "10d")
	if err != nil {
		t.Fatal(err)
	}
	// server 1: 100 % of one vCPU on 2 cores = 50 %; server 2: 4 cores = 25 %
	if !regexpLine(out, "2026-12-12", "50.0%") || !regexpLine(out, "2026-12-16", "25.0%") {
		t.Errorf("rows missing:\n%s", out)
	}
	if !regexpLine(out, "deleted", "(1)") || !regexpLine(out, "created", "(2)") {
		t.Errorf("rotation events missing:\n%s", out)
	}
}

func TestHistoryEmpty(t *testing.T) {
	env := testEnv(t, noAPI(t))
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "history", "myapp-staging")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "run: hcloud-metrics sync myapp-staging") {
		t.Fatalf("out = %q", out)
	}
}

func TestHistorySpike(t *testing.T) {
	env := testEnv(t, noAPI(t))
	register(t, env, "myapp-staging", "t")
	seed(t, env, func(st *store.Store) {
		st.UpsertServers("myapp-staging", []hetzner.Server{{ID: 1, Name: "web", Cores: 2}}, dec(10))
		for d, v := range map[int]float64{10: 10, 11: 10, 12: 10, 13: 40} {
			st.InsertSeries("myapp-staging", 1, hetzner.Series{"disk.0.bandwidth.write": hourly(dec(d), v), "cpu": hourly(dec(d), 10)})
		}
	})
	out, _, err := run(t, env, "", "history", "myapp-staging")
	if err != nil {
		t.Fatal(err)
	}
	if !regexpLine(out, "2026-12-13", "disk.0.bandwidth.write") {
		t.Fatalf("spike flag missing:\n%s", out)
	}
}

func TestHistoryServerFilterAndJSON(t *testing.T) {
	env := testEnv(t, noAPI(t))
	register(t, env, "myapp-staging", "t")
	seed(t, env, func(st *store.Store) {
		st.UpsertServers("myapp-staging", []hetzner.Server{{ID: 1, Name: "web", Cores: 1}, {ID: 2, Name: "db", Cores: 1}}, dec(15))
		st.InsertSeries("myapp-staging", 1, hetzner.Series{"cpu": hourly(dec(15), 90)})
		st.InsertSeries("myapp-staging", 2, hetzner.Series{"cpu": hourly(dec(15), 5)})
		st.InsertSnapshot("myapp-staging", "storage_box", "backup", "storage.used_bytes", dec(15), 100)
		st.InsertSnapshot("myapp-staging", "storage_box", "backup", "storage.used_bytes", dec(17), 300)
	})
	out, _, err := run(t, env, "", "history", "myapp-staging", "--server", "web", "--by", "hour", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Rows []struct {
			Server string `json:"server"`
			CPU    struct {
				P95 float64 `json:"p95"`
			} `json:"cpu"`
		} `json:"rows"`
		Flags        []struct{ Reason string } `json:"flags"`
		StorageBoxes []struct {
			Name      string  `json:"name"`
			FirstUsed float64 `json:"first_used_bytes"`
			LastUsed  float64 `json:"last_used_bytes"`
		} `json:"storage_boxes"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(got.Rows) != 12 {
		t.Fatalf("rows = %d, want 12 hourly rows of web only", len(got.Rows))
	}
	for _, r := range got.Rows {
		if r.Server != "web" || r.CPU.P95 != 90 {
			t.Fatalf("row = %+v", r)
		}
	}
	if len(got.Flags) == 0 || !strings.Contains(got.Flags[0].Reason, "cpu p95 90.0%") {
		t.Fatalf("flags = %+v", got.Flags)
	}
	if len(got.StorageBoxes) != 1 || got.StorageBoxes[0].FirstUsed != 100 || got.StorageBoxes[0].LastUsed != 300 {
		t.Fatalf("storage = %+v", got.StorageBoxes)
	}
}

func TestHistoryBadBy(t *testing.T) {
	env := testEnv(t, noAPI(t))
	register(t, env, "myapp-staging", "t")
	if _, _, err := run(t, env, "", "history", "myapp-staging", "--by", "week"); err == nil {
		t.Fatal("want error for --by week")
	}
}

func TestHistoryFirstSyncNoFalseRotation(t *testing.T) {
	env := testEnv(t, noAPI(t))
	register(t, env, "myapp-staging", "t")
	seed(t, env, func(st *store.Store) {
		// running for weeks, first synced today
		old := hetzner.Server{ID: 1, Name: "myapp-staging-20261101-100000", Cores: 2, Created: dec(1).AddDate(0, -1, 0)}
		st.UpsertServers("myapp-staging", []hetzner.Server{old}, dec(18))
		st.InsertSeries("myapp-staging", 1, hetzner.Series{"cpu": hourly(dec(10), 50)})
	})
	out, _, err := run(t, env, "", "history", "myapp-staging")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "first seen") || strings.Contains(out, "created") {
		t.Fatalf("server that predates the range reported as new:\n%s", out)
	}
}

func TestHistoryDeletionWindow(t *testing.T) {
	env := testEnv(t, noAPI(t))
	register(t, env, "myapp-staging", "t")
	seed(t, env, func(st *store.Store) {
		a := hetzner.Server{ID: 1, Name: "old", Cores: 2, Created: dec(1)}
		b := hetzner.Server{ID: 2, Name: "new", Cores: 2, Created: dec(13)}
		st.UpsertServers("myapp-staging", []hetzner.Server{a}, dec(12)) // last seen Friday
		st.UpsertServers("myapp-staging", []hetzner.Server{b}, dec(15)) // Mac wakes Monday
		st.MarkDeleted("myapp-staging", []int64{2}, dec(15))
		st.InsertSeries("myapp-staging", 2, hetzner.Series{"cpu": hourly(dec(14), 10)})
	})
	out, _, err := run(t, env, "", "history", "myapp-staging")
	if err != nil {
		t.Fatal(err)
	}
	if !regexpLine(out, "new (2)", "created") {
		t.Errorf("new server should be reported as created at its Hetzner creation time:\n%s", out)
	}
	want := "old (1) deleted between " + dec(12).Local().Format("2006-01-02 15:04") + " and " + dec(15).Local().Format("2006-01-02 15:04")
	if !strings.Contains(out, want) {
		t.Errorf("want %q in:\n%s", want, out)
	}
}

func TestHistoryTimesUTCInJSONAndZoneInTable(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("CET", 3600)
	defer func() { time.Local = old }()
	env := testEnv(t, noAPI(t))
	register(t, env, "myapp-staging", "t")
	seed(t, env, func(st *store.Store) {
		st.UpsertServers("myapp-staging", []hetzner.Server{{ID: 1, Name: "web", Cores: 1}}, dec(15))
		st.InsertSeries("myapp-staging", 1, hetzner.Series{"cpu": hourly(dec(15), 10)})
	})
	out, _, err := run(t, env, "", "history", "myapp-staging", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		TimeZone string `json:"time_zone"`
		From     string `json:"from"`
		Rows     []struct {
			Bucket string `json:"bucket"`
			Start  string `json:"start"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.TimeZone != "CET (UTC+01:00)" || !strings.HasSuffix(got.From, "Z") || got.Rows[0].Start != "2026-12-14T23:00:00Z" || got.Rows[0].Bucket != "2026-12-15" {
		t.Fatalf("parsed = %+v", got)
	}
	out, _, err = run(t, env, "", "history", "myapp-staging")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "times in CET (UTC+01:00)") {
		t.Fatalf("table does not name the zone:\n%s", out)
	}
}
