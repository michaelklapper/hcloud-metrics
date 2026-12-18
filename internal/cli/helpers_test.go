package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/creds"
	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
	"github.com/zalando/go-keyring"
)

// testEnv returns an Env whose clients talk to h and whose home is a temp dir.
func testEnv(t *testing.T, h http.HandlerFunc) *Env {
	t.Helper()
	keyring.MockInit()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("non-GET request %s %s", r.Method, r.URL)
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return &Env{
		Home: t.TempDir(),
		Now:  func() time.Time { return time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC) },
		NewClient: func(token string) *hetzner.Client {
			c := hetzner.New(token)
			c.CloudBase, c.BoxBase = srv.URL, srv.URL
			return c
		},
		Sleep: func(context.Context, time.Duration) {},
	}
}

// register stores a token and registers project in env's home.
func register(t *testing.T, env *Env, project, token string) {
	t.Helper()
	if err := creds.SetToken(project, token); err != nil {
		t.Fatal(err)
	}
	if err := env.registry().Add(project); err != nil {
		t.Fatal(err)
	}
}

// run executes the CLI with args and returns stdout, stderr and the error.
func run(t *testing.T, env *Env, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	env.Out, env.Err, env.In = &out, &errOut, strings.NewReader(stdin)
	cmd := newRootCmd(env)
	cmd.SetArgs(append([]string{"--home", env.Home}, args...))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

// sleepRecorder returns an Env.Sleep that records durations instead of waiting.
func sleepRecorder(into *[]time.Duration) func(context.Context, time.Duration) {
	return func(_ context.Context, d time.Duration) { *into = append(*into, d) }
}

// withRemaining makes every response report the given RateLimit-Remaining.
func withRemaining(t *testing.T, env *Env, remaining string) *Env {
	t.Helper()
	inner := env.NewClient
	env.NewClient = func(token string) *hetzner.Client {
		c := inner(token)
		c.HTTP = &http.Client{Transport: headerOverride{remaining: remaining}}
		return c
	}
	return env
}

type headerOverride struct{ remaining string }

func (h headerOverride) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		resp.Header.Set("RateLimit-Limit", "3600")
		resp.Header.Set("RateLimit-Remaining", h.remaining)
	}
	return resp, err
}
