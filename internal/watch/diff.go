// Package watch compares two snapshots of a project and describes what moved:
// servers appearing, changing labels or status, being deleted, and the
// floating IP and volumes changing hands — the steps of a server rotation.
package watch

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
)

// State is what watch compares between ticks.
type State struct {
	Servers     map[int64]hetzner.Server
	Volumes     map[int64]hetzner.Volume
	FloatingIPs map[int64]hetzner.FloatingIP
}

// Event is one observed change.
type Event struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// Diff lists the changes from prev to cur, servers first, in ID order.
func Diff(prev, cur State, at time.Time) []Event {
	var out []Event
	add := func(format string, a ...any) { out = append(out, Event{At: at, Text: fmt.Sprintf(format, a...)}) }

	for _, id := range sortedKeys(cur.Servers) {
		c := cur.Servers[id]
		p, existed := prev.Servers[id]
		if !existed {
			add("server %s (%d) appeared %s %s", c.Name, c.ID, labels(c.Labels), c.Status)
			continue
		}
		if p.Status != c.Status {
			add("server %s status %s → %s", c.Name, p.Status, c.Status)
		}
		if !maps.Equal(p.Labels, c.Labels) {
			add("server %s labels %s → %s", c.Name, labels(p.Labels), labels(c.Labels))
		}
		if p.Name != c.Name {
			add("server %s (%d) renamed to %s", p.Name, c.ID, c.Name)
		}
	}
	for _, id := range sortedKeys(prev.Servers) {
		if _, ok := cur.Servers[id]; !ok {
			p := prev.Servers[id]
			add("server %s (%d) deleted", p.Name, p.ID)
		}
	}

	name := func(id *int64) string {
		if id == nil {
			return ""
		}
		if s, ok := cur.Servers[*id]; ok {
			return s.Name
		}
		if s, ok := prev.Servers[*id]; ok {
			return s.Name
		}
		return fmt.Sprintf("#%d", *id)
	}
	for _, id := range sortedKeys(cur.FloatingIPs) {
		c := cur.FloatingIPs[id]
		p, ok := prev.FloatingIPs[id]
		if ok && sameTarget(p.ServerID, c.ServerID) {
			continue
		}
		if c.ServerID == nil {
			add("floating ip %s unassigned", c.IP)
		} else {
			add("floating ip %s → %s", c.IP, name(c.ServerID))
		}
	}
	for _, id := range sortedKeys(cur.Volumes) {
		c := cur.Volumes[id]
		p, ok := prev.Volumes[id]
		if ok && sameTarget(p.ServerID, c.ServerID) {
			continue
		}
		if c.ServerID == nil {
			add("volume %s detached", c.Name)
		} else {
			add("volume %s → %s", c.Name, name(c.ServerID))
		}
	}
	return out
}

func sameTarget(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func labels(l map[string]string) string {
	parts := make([]string, 0, len(l))
	for _, k := range slices.Sorted(maps.Keys(l)) {
		parts = append(parts, k+"="+l[k])
	}
	return "[" + strings.Join(parts, " ") + "]"
}

func sortedKeys[V any](m map[int64]V) []int64 {
	return slices.Sorted(maps.Keys(m))
}
