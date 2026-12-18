package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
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

func TestWatchWaitsForRateBudget(t *testing.T) {
	var requests atomic.Int32
	env := testEnv(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		projectAPI{servers: web7}.handler(t)(w, r)
	})
	// budget used up; Hetzner refills it evenly until reset, when it is
	// full again: 36 per hour is one request every 100 s
	reset := env.Now().Add(time.Hour).Unix()
	inner := env.NewClient
	env.NewClient = func(token string) *hetzner.Client {
		c := inner(token)
		c.HTTP = &http.Client{Transport: rateHeaders{limit: "36", remaining: "0", reset: fmt.Sprint(reset)}}
		return c
	}
	register(t, env, "myapp-staging", "t")
	var slept []time.Duration
	var perRefresh int32
	env.Sleep = func(_ context.Context, d time.Duration) {
		perRefresh = requests.Load() // requests of the first refresh
		slept = append(slept, d)
	}
	out, _, err := run(t, env, "", "watch", "myapp-staging", "--ticks", "2", "--interval", "5s")
	if err != nil {
		t.Fatal(err)
	}
	want := time.Duration(perRefresh) * 100 * time.Second
	if len(slept) != 1 || slept[0] != want {
		t.Errorf("slept = %v, want %v (budget for %d requests)", slept, want, perRefresh)
	}
	wantAt := env.Now().Add(want).Local().Format("15:04:05")
	if !strings.Contains(out, "rate limit used up — waiting until "+wantAt) {
		t.Errorf("footer lacks the wait:\n%s", out)
	}
}

func TestRateWait(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	full := hetzner.RateLimit{Limit: 3600, Remaining: 0, Reset: now.Add(time.Hour)}
	for _, c := range []struct {
		name string
		rate hetzner.RateLimit
		need int
		want time.Duration
	}{
		{"enough left", hetzner.RateLimit{Limit: 3600, Remaining: 10, Reset: now.Add(time.Minute)}, 5, 0},
		{"empty, refills 1/s", full, 5, 5 * time.Second},
		{"two left", hetzner.RateLimit{Limit: 3600, Remaining: 2, Reset: now.Add(3598 * time.Second)}, 5, 3 * time.Second},
		{"no headers", hetzner.RateLimit{}, 5, 0},
		{"reset passed", hetzner.RateLimit{Limit: 3600, Remaining: 0, Reset: now.Add(-time.Second)}, 5, 0},
	} {
		if got := rateWait(c.rate, c.need, now); got != c.want {
			t.Errorf("%s: rateWait = %v, want %v", c.name, got, c.want)
		}
	}
}

type rateHeaders struct{ limit, remaining, reset string }

func (h rateHeaders) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		resp.Header.Set("RateLimit-Limit", h.limit)
		resp.Header.Set("RateLimit-Remaining", h.remaining)
		resp.Header.Set("RateLimit-Reset", h.reset)
	}
	return resp, err
}

func TestWatchWithoutProjectNamesTheChoices(t *testing.T) {
	env := testEnv(t, noAPI(t))
	register(t, env, "myapp-staging", "t")
	register(t, env, "myapp-production", "t")
	_, _, err := run(t, env, "", "watch", "--ticks", "1")
	if err == nil || !strings.Contains(err.Error(), "watch <project>") || !strings.Contains(err.Error(), "myapp-production") {
		t.Fatalf("err = %v", err)
	}
}

func TestCountdownShowsEverySecondLeft(t *testing.T) {
	for _, tc := range []struct {
		d         time.Duration
		wantSlept []time.Duration
		wantShown []string
	}{
		{15 * time.Second, slices.Repeat([]time.Duration{time.Second}, 15),
			[]string{"14s", "13s", "12s", "11s", "10s", "9s", "8s", "7s", "6s", "5s", "4s", "3s", "2s", "1s"}},
		// a rate wait is rarely whole seconds: the first step takes the
		// fraction, so every later number on screen is a whole second
		{2500 * time.Millisecond, []time.Duration{500 * time.Millisecond, time.Second, time.Second},
			[]string{"2s", "1s"}},
	} {
		var slept []time.Duration
		var shown []string
		countdown(context.Background(), sleepRecorder(&slept), tc.d, func(left time.Duration) {
			shown = append(shown, secondsLeft(left).String())
		})
		if !slices.Equal(slept, tc.wantSlept) {
			t.Errorf("%s: slept %v, want %v", tc.d, slept, tc.wantSlept)
		}
		if !slices.Equal(shown, tc.wantShown) {
			t.Errorf("%s: shown %v, want %v", tc.d, shown, tc.wantShown)
		}
	}
}

func TestCountdownStopsOnCtrlC(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var slept []time.Duration
	shows := 0
	countdown(ctx, func(_ context.Context, d time.Duration) {
		slept = append(slept, d)
		if len(slept) == 3 {
			cancel()
		}
	}, 15*time.Second, func(time.Duration) { shows++ })
	if len(slept) != 3 || shows != 2 {
		t.Fatalf("slept %d times, showed %d times; want 3 and 2", len(slept), shows)
	}
}

func TestWatchFooterCountsDown(t *testing.T) {
	rate := hetzner.RateLimit{Limit: 3600, Remaining: 3595}
	if got := watchFooter(rate, 14*time.Second, false, time.Time{}); !strings.Contains(got, "next refresh in 14s") {
		t.Errorf("footer = %q", got)
	}
	until := time.Date(2026, 12, 18, 12, 0, 42, 0, time.UTC)
	got := watchFooter(rate, 41300*time.Millisecond, false, until)
	if want := "waiting until " + until.Local().Format("15:04:05") + " (42s)"; !strings.Contains(got, want) {
		t.Errorf("footer = %q, want %q", got, want)
	}
}

func TestWatchFrameRedrawsInPlace(t *testing.T) {
	frame := terminalFrame("line one\nfooter 9s\n")
	if want := "\033[Hline one\033[K\nfooter 9s\033[K\n\033[J"; frame != want {
		t.Fatalf("frame = %q, want %q", frame, want)
	}
}
