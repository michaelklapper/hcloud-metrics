package watch

import (
	"strings"
	"testing"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
)

func id(v int64) *int64 { return &v }

func state(servers ...hetzner.Server) State {
	s := State{Servers: map[int64]hetzner.Server{}, Volumes: map[int64]hetzner.Volume{}, FloatingIPs: map[int64]hetzner.FloatingIP{}}
	for _, sv := range servers {
		s.Servers[sv.ID] = sv
	}
	return s
}

func texts(evs []Event) string {
	var out []string
	for _, e := range evs {
		out = append(out, e.Text)
	}
	return strings.Join(out, "\n")
}

var at = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

func TestDiffRotation(t *testing.T) {
	a := hetzner.Server{ID: 1, Name: "myapp-staging-1", Status: "running", Labels: map[string]string{"app": "myapp", "env": "staging"}}
	b := hetzner.Server{ID: 2, Name: "myapp-staging-2", Status: "initializing", Labels: map[string]string{"app": "myapp-pending", "env": "staging"}}

	ev := Diff(state(a), state(a, b), at)
	if got := texts(ev); got != "server myapp-staging-2 (2) appeared [app=myapp-pending env=staging] initializing" {
		t.Fatalf("appear: %q", got)
	}

	b2 := b
	b2.Status = "running"
	b2.Labels = map[string]string{"app": "myapp", "env": "staging"}
	got := texts(Diff(state(a, b), state(b2), at))
	for _, want := range []string{
		"server myapp-staging-2 status initializing → running",
		"server myapp-staging-2 labels [app=myapp-pending env=staging] → [app=myapp env=staging]",
		"server myapp-staging-1 (1) deleted",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if len(Diff(state(a), state(a), at)) != 0 {
		t.Error("no change must give no events")
	}
}

func TestDiffFloatingIPMoves(t *testing.T) {
	a := hetzner.Server{ID: 1, Name: "old"}
	b := hetzner.Server{ID: 2, Name: "new"}
	prev, cur := state(a, b), state(a, b)
	prev.FloatingIPs[9] = hetzner.FloatingIP{ID: 9, IP: "203.0.113.5", ServerID: id(1)}
	cur.FloatingIPs[9] = hetzner.FloatingIP{ID: 9, IP: "203.0.113.5", ServerID: id(2)}
	ev := Diff(prev, cur, at)
	if len(ev) != 1 || ev[0].Text != "floating ip 203.0.113.5 → new" || !ev[0].At.Equal(at) {
		t.Fatalf("events = %+v", ev)
	}
}

func TestDiffVolumeMoves(t *testing.T) {
	a := hetzner.Server{ID: 1, Name: "old"}
	b := hetzner.Server{ID: 2, Name: "new"}
	s1, s2, s3 := state(a, b), state(a, b), state(b)
	s1.Volumes[5] = hetzner.Volume{ID: 5, Name: "data", ServerID: id(1)}
	s2.Volumes[5] = hetzner.Volume{ID: 5, Name: "data"}
	s3.Volumes[5] = hetzner.Volume{ID: 5, Name: "data", ServerID: id(2)}
	if got := texts(Diff(s1, s2, at)); got != "volume data detached" {
		t.Fatalf("detach: %q", got)
	}
	if got := texts(Diff(s2, s3, at)); !strings.Contains(got, "volume data → new") {
		t.Fatalf("attach: %q", got)
	}
}
