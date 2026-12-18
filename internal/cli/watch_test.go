package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWatchTicksShowsRotation(t *testing.T) {
	var serverCalls atomic.Int32
	api := projectAPI{}
	env := testEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/servers" {
			n := serverCalls.Add(1)
			list := `[{"id":1,"name":"old","status":"running","server_type":{"cores":2},"labels":{"app":"myapp"}}]`
			if n >= 2 {
				list = `[{"id":1,"name":"old","status":"running","server_type":{"cores":2},"labels":{"app":"myapp"}},
				         {"id":2,"name":"new","status":"initializing","server_type":{"cores":2},"labels":{"app":"myapp-pending"}}]`
			}
			w.Header().Set("RateLimit-Limit", "3600")
			w.Header().Set("RateLimit-Remaining", "3000")
			fmt.Fprint(w, `{"servers":`+list+`,"meta":{"pagination":{"next_page":null}}}`)
			return
		}
		api.handler(t)(w, r)
	})
	var slept []time.Duration
	env.Sleep = sleepRecorder(&slept)
	register(t, env, "myapp-staging", "t")

	out, _, err := run(t, env, "", "watch", "myapp-staging", "--ticks", "2", "--interval", "5s")
	if err != nil {
		t.Fatal(err)
	}
	if c := strings.Count(out, "SERVER"); c != 2 {
		t.Errorf("server table printed %d times, want 2:\n%s", c, out)
	}
	if !strings.Contains(out, "server new (2) appeared [app=myapp-pending] initializing") {
		t.Errorf("rotation event missing:\n%s", out)
	}
	if len(slept) != 1 || slept[0] != 5*time.Second {
		t.Errorf("slept = %v, want one 5s pause between two ticks", slept)
	}
}

func TestWatchBacksOff(t *testing.T) {
	env := testEnv(t, func(w http.ResponseWriter, r *http.Request) {
		projectAPI{servers: web7}.handler(t)(w, r)
	})
	// every response reports few requests left
	env = withRemaining(t, env, "100")
	register(t, env, "myapp-staging", "t")
	var slept []time.Duration
	env.Sleep = sleepRecorder(&slept)
	out, _, err := run(t, env, "", "watch", "myapp-staging", "--ticks", "2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "rate limit low") || !strings.Contains(out, "next refresh in 30s") {
		t.Errorf("footer lacks back-off:\n%s", out)
	}
	if len(slept) != 1 || slept[0] != 30*time.Second {
		t.Errorf("slept = %v, want 30s", slept)
	}
}

func TestWatchKeepsGoingAfterError(t *testing.T) {
	var calls atomic.Int32
	env := testEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/servers" && calls.Add(1) == 1 {
			w.WriteHeader(503)
			fmt.Fprint(w, `{"error":{"code":"unavailable","message":"try later"}}`)
			return
		}
		projectAPI{servers: web7}.handler(t)(w, r)
	})
	env.Sleep = sleepRecorder(new([]time.Duration))
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "watch", "myapp-staging", "--ticks", "2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "try later") || !strings.Contains(out, "myapp-staging-1") {
		t.Errorf("want error footer then data:\n%s", out)
	}
}

func TestWatchIntervalMinimum(t *testing.T) {
	env := testEnv(t, projectAPI{}.handler(t))
	register(t, env, "myapp-staging", "t")
	if _, _, err := run(t, env, "", "watch", "myapp-staging", "--interval", "1s", "--ticks", "1"); err == nil {
		t.Fatal("want error for --interval below 5s")
	}
}

func TestWatchShowsServerWarnings(t *testing.T) {
	env := testEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/servers/7/metrics" {
			w.WriteHeader(503)
			fmt.Fprint(w, `{"error":{"code":"unavailable","message":"metrics not ready"}}`)
			return
		}
		projectAPI{servers: web7}.handler(t)(w, r)
	})
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "watch", "myapp-staging", "--ticks", "1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "myapp-staging-1") || !strings.Contains(out, "metrics not ready") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestWatchJSONLines(t *testing.T) {
	env := testEnv(t, projectAPI{servers: web7}.handler(t))
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "watch", "myapp-staging", "--ticks", "2", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || strings.Contains(out, "\033") {
		t.Fatalf("want 2 JSON lines, no escape codes:\n%s", out)
	}
	for _, l := range lines {
		var tick struct {
			CollectedAt string `json:"collected_at"`
			Project     struct {
				Name    string `json:"name"`
				Servers []any  `json:"servers"`
			} `json:"project"`
			Events []any `json:"events"`
		}
		if err := json.Unmarshal([]byte(l), &tick); err != nil {
			t.Fatalf("line %q: %v", l, err)
		}
		if !strings.HasSuffix(tick.CollectedAt, "Z") || tick.Project.Name != "myapp-staging" || len(tick.Project.Servers) != 1 || tick.Events == nil {
			t.Fatalf("tick = %+v", tick)
		}
	}
}

func TestWatchRejectsCSV(t *testing.T) {
	env := testEnv(t, projectAPI{servers: web7}.handler(t))
	register(t, env, "myapp-staging", "t")
	if _, _, err := run(t, env, "", "watch", "myapp-staging", "--ticks", "1", "-o", "csv"); err == nil {
		t.Fatal("want an error for -o csv")
	}
}

func TestWatchSelectorStillReportsWholeRotation(t *testing.T) {
	var serverCalls atomic.Int32
	api := projectAPI{}
	env := testEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/servers" {
			list := `[{"id":1,"name":"old","status":"running","server_type":{"cores":2},"labels":{"app":"myapp"}}]`
			if serverCalls.Add(1) >= 2 {
				list = `[{"id":1,"name":"old","status":"running","server_type":{"cores":2},"labels":{"app":"myapp"}},
				         {"id":2,"name":"new","status":"running","server_type":{"cores":2},"labels":{"app":"myapp-pending"}}]`
			}
			fmt.Fprint(w, `{"servers":`+list+`,"meta":{"pagination":{"next_page":null}}}`)
			return
		}
		api.handler(t)(w, r)
	})
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "watch", "myapp-staging", "-l", "app=myapp", "--ticks", "2")
	if err != nil {
		t.Fatal(err)
	}
	if regexpLine(out, "myapp-staging  new", "running") {
		t.Errorf("table shows a server the selector excludes:\n%s", out)
	}
	if !strings.Contains(out, "server new (2) appeared") {
		t.Errorf("rotation events must cover every server:\n%s", out)
	}
}
