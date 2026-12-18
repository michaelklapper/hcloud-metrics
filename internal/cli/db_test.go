package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
	"github.com/michaelklapper/hcloud-metrics/internal/store"
)

func seedWeek(t *testing.T, env *Env) {
	seed(t, env, func(st *store.Store) {
		st.UpsertServers("myapp-staging", []hetzner.Server{{ID: 1, Name: "web", Cores: 1}}, dec(10))
		for d := 11; d <= 18; d++ {
			st.InsertSeries("myapp-staging", 1, hetzner.Series{"cpu": hourly(dec(d).Add(-12*time.Hour), 10)})
		}
	})
}

func TestDBShowsSizeAndGrowth(t *testing.T) {
	env := testEnv(t, noAPI(t))
	seedWeek(t, env)
	out, _, err := run(t, env, "", "db")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"metrics.db", "size", "growth", "per day", "myapp-staging", "--keep 120d"} {
		if !strings.Contains(out, want) {
			t.Errorf("db output lacks %q:\n%s", want, out)
		}
	}
	out, _, err = run(t, env, "", "db", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Path        string  `json:"path"`
		SizeBytes   int64   `json:"size_bytes"`
		BytesPerDay float64 `json:"growth_bytes_per_day"`
		Projects    []struct {
			Project string `json:"project"`
			Samples int    `json:"samples"`
		} `json:"projects"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got.Path, "metrics.db") || got.SizeBytes <= 0 || got.BytesPerDay <= 0 ||
		len(got.Projects) != 1 || got.Projects[0].Samples != 96 {
		t.Fatalf("parsed = %+v", got)
	}
}

func TestDBEmpty(t *testing.T) {
	env := testEnv(t, noAPI(t))
	out, _, err := run(t, env, "", "db")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no data yet") {
		t.Fatalf("out = %s", out)
	}
}

func TestScheduleStatusShowsDatabaseSize(t *testing.T) {
	env := testEnv(t, noAPI(t))
	seedWeek(t, env)
	stubLaunchd(t, "/opt/bin/hcloud-metrics")
	out, _, err := run(t, env, "", "schedule", "status")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "database: ") || !strings.Contains(out, "hcloud-metrics db") {
		t.Fatalf("out = %s", out)
	}
}

func TestDBGrowthUsesActualSpanWhenYoungerThanAWeek(t *testing.T) {
	env := testEnv(t, noAPI(t))
	now := env.Now()
	seed(t, env, func(st *store.Store) {
		var smp []hetzner.Sample
		for m := 12 * 60; m > 0; m-- { // the last 12 hours, one per minute
			smp = append(smp, hetzner.Sample{TS: now.Add(-time.Duration(m) * time.Minute), Value: 1})
		}
		st.InsertSeries("myapp-staging", 1, hetzner.Series{"cpu": smp})
	})
	out, _, err := run(t, env, "", "db", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		SizeBytes   int64   `json:"size_bytes"`
		BytesPerDay float64 `json:"growth_bytes_per_day"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	// 12 hours of data: a day adds about twice the current size
	if got.BytesPerDay < 1.5*float64(got.SizeBytes) {
		t.Fatalf("growth %.0f B/day for %d B of 12 h data: divided by 7 days instead of 12 h", got.BytesPerDay, got.SizeBytes)
	}
}
