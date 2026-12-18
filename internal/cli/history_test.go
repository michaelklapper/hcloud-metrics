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

func TestHistorySelectorFollowsRotation(t *testing.T) {
	env := testEnv(t, noAPI(t))
	register(t, env, "myapp-staging", "t")
	seed(t, env, func(st *store.Store) {
		a := func(app string) hetzner.Server {
			return hetzner.Server{ID: 1, Name: "myapp-staging-20261201-1000", Cores: 2, Labels: map[string]string{"app": app}}
		}
		b := func(app string) hetzner.Server {
			return hetzner.Server{ID: 2, Name: "myapp-staging-20261214-1000", Cores: 2, Labels: map[string]string{"app": app}}
		}
		mon := hetzner.Server{ID: 3, Name: "monitor", Cores: 1, Labels: map[string]string{"app": "monitoring"}}
		st.UpsertServers("myapp-staging", []hetzner.Server{a("myapp"), mon}, dec(12))
		st.UpsertServers("myapp-staging", []hetzner.Server{a("myapp-retired"), b("myapp-pending"), mon}, dec(14))
		st.UpsertServers("myapp-staging", []hetzner.Server{b("myapp"), mon}, dec(15))
		st.MarkDeleted("myapp-staging", []int64{2, 3}, dec(15))
		for id := int64(1); id <= 3; id++ {
			st.InsertSeries("myapp-staging", id, hetzner.Series{"cpu": hourly(dec(14), 50)})
		}
	})
	out, _, err := run(t, env, "", "history", "myapp-staging", "-l", "app=myapp")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "myapp-staging-20261201-1000") || !strings.Contains(out, "myapp-staging-20261214-1000") || regexpLine(out, "monitor (3)", "%") {
		t.Fatalf("-l app=myapp must follow the role across the rotation:\n%s", out)
	}
}

func TestHistoryResizeNormalizesPerPeriod(t *testing.T) {
	env := testEnv(t, noAPI(t))
	register(t, env, "myapp-staging", "t")
	seed(t, env, func(st *store.Store) {
		st.UpsertServers("myapp-staging", []hetzner.Server{{ID: 1, Name: "web", Cores: 2, Type: "cx22"}}, dec(12))
		st.UpsertServers("myapp-staging", []hetzner.Server{{ID: 1, Name: "web", Cores: 4, Type: "cx32"}}, dec(14))
		st.InsertSeries("myapp-staging", 1, hetzner.Series{"cpu": hourly(dec(12), 100)})
		st.InsertSeries("myapp-staging", 1, hetzner.Series{"cpu": hourly(dec(15), 100)})
	})
	out, _, err := run(t, env, "", "history", "myapp-staging", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Rows []struct {
			Bucket string `json:"bucket"`
			VCPUs  int    `json:"vcpus"`
			CPU    struct {
				Avg float64 `json:"avg"`
			} `json:"cpu"`
		} `json:"rows"`
		Events []struct{ Text string } `json:"events"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Rows) != 2 || got.Rows[0].CPU.Avg != 50 || got.Rows[0].VCPUs != 2 || got.Rows[1].CPU.Avg != 25 || got.Rows[1].VCPUs != 4 {
		t.Fatalf("rows = %+v, want 50%% on 2 vCPUs then 25%% on 4", got.Rows)
	}
	found := false
	for _, e := range got.Events {
		found = found || strings.Contains(e.Text, "web (1) resized from cx22 (2 vCPU) to cx32 (4 vCPU)")
	}
	if !found {
		t.Fatalf("no resize event: %+v", got.Events)
	}
}

func TestHistoryActiveServerAndFloatingIPMove(t *testing.T) {
	env := testEnv(t, noAPI(t))
	register(t, env, "myapp-staging", "t")
	seed(t, env, func(st *store.Store) {
		st.UpsertServers("myapp-staging", []hetzner.Server{{ID: 1, Name: "old", Cores: 1}, {ID: 2, Name: "new", Cores: 1}}, dec(12))
		for d := 12; d <= 15; d++ {
			for id := int64(1); id <= 2; id++ {
				st.InsertSeries("myapp-staging", id, hetzner.Series{"cpu": hourly(dec(d), 10)})
			}
			target := 1.0
			if d >= 14 {
				target = 2
			}
			st.InsertSnapshot("myapp-staging", "floating_ip", "203.0.113.5", "server_id", dec(d), target)
		}
	})
	out, _, err := run(t, env, "", "history", "myapp-staging", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Rows []struct {
			Bucket string `json:"bucket"`
			Server string `json:"server"`
			Active string `json:"active"`
		} `json:"rows"`
		Events []struct{ Text string } `json:"events"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	active := map[string]string{}
	for _, r := range got.Rows {
		active[r.Bucket+" "+r.Server] = r.Active
	}
	if active["2026-12-12 old"] != "yes" || active["2026-12-12 new"] != "no" || active["2026-12-15 new"] != "yes" || active["2026-12-15 old"] != "no" {
		t.Fatalf("active = %v", active)
	}
	moved := false
	for _, e := range got.Events {
		moved = moved || strings.Contains(e.Text, "floating IP 203.0.113.5 moved from old (1) to new (2)")
	}
	if !moved {
		t.Fatalf("no floating IP event: %+v", got.Events)
	}
	out, _, _ = run(t, env, "", "history", "myapp-staging")
	if !strings.Contains(out, "ACTIVE") {
		t.Fatalf("table lacks ACTIVE:\n%s", out)
	}
}

func TestHistoryWithoutProjectUsesTheOnlyOne(t *testing.T) {
	env := testEnv(t, noAPI(t))
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "history")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no data stored for myapp-staging") {
		t.Fatalf("out = %q", out)
	}
}

func TestHistoryWithoutProjectNamesTheChoices(t *testing.T) {
	env := testEnv(t, noAPI(t))
	register(t, env, "myapp-staging", "t")
	register(t, env, "myapp-production", "t")
	_, _, err := run(t, env, "", "history")
	if err == nil {
		t.Fatal("want an error with several projects registered")
	}
	for _, want := range []string{"myapp-staging", "myapp-production", "history <project>"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want %q", err, want)
		}
	}
}
