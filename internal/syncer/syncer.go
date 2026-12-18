// Package syncer copies a project's metrics from Hetzner into the local store,
// starting where the last run stopped, so history survives server rotations.
package syncer

import (
	"context"
	"fmt"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
	"github.com/michaelklapper/hcloud-metrics/internal/store"
)

// Step is the resolution stored locally.
const Step = time.Minute

// MinRemaining: below this many API requests left, sync stops.
const MinRemaining = 50

// Result summarizes one project's sync.
type Result struct {
	Project  string   `json:"project"`
	Servers  int      `json:"servers"`
	Samples  int      `json:"samples"`
	Warnings []string `json:"warnings,omitempty"`
}

// Sync records servers, floating IP targets, samples, traffic counters and storage box usage for
// project up to now. Rows written before an error stay written.
func Sync(ctx context.Context, project string, c *hetzner.Client, st *store.Store, now time.Time) (Result, error) {
	res := Result{Project: project}
	now = now.UTC()

	servers, err := c.Servers(ctx)
	if err != nil {
		return res, wrap(project, c, err)
	}
	res.Servers = len(servers)
	if err := st.UpsertServers(project, servers, now); err != nil {
		return res, err
	}
	live := make([]int64, len(servers))
	for i, s := range servers {
		live[i] = s.ID
	}
	if err := st.MarkDeleted(project, live, now); err != nil {
		return res, err
	}

	for _, s := range servers {
		for metric, v := range map[string]int64{
			"traffic.ingoing_bytes":  s.IngoingTraffic,
			"traffic.outgoing_bytes": s.OutgoingTraffic,
			"traffic.included_bytes": s.IncludedTraffic,
		} {
			if err := st.InsertSnapshot(project, "traffic", s.Name, metric, now, float64(v)); err != nil {
				return res, err
			}
		}
	}

	// which server each floating IP points at (0 = unassigned): history
	// uses it to mark the active server and to date rotations
	fips, err := c.FloatingIPs(ctx)
	switch {
	case hetzner.IsForbidden(err) || hetzner.IsNotFound(err):
		res.Warnings = append(res.Warnings, fmt.Sprintf("floating IPs not readable with this token: %v", err))
	case err != nil:
		return res, wrap(project, c, err)
	}
	for _, f := range fips {
		var target int64
		if f.ServerID != nil {
			target = *f.ServerID
		}
		if err := st.InsertSnapshot(project, "floating_ip", f.IP, "server_id", now, float64(target)); err != nil {
			return res, err
		}
	}

	for _, s := range servers {
		from := now.Add(-hetzner.Retention)
		if last, ok, err := st.LastSample(project, s.ID); err != nil {
			return res, err
		} else if ok {
			from = last.Add(Step)
		}
		// one request-sized window at a time: each is stored before the
		// next is fetched, and the rate limit is checked in between
		window := (hetzner.MaxSamples - 1) * Step
		for wFrom := from; wFrom.Before(now); wFrom = wFrom.Add(window) {
			if err := rateCheck(project, c); err != nil {
				return res, err
			}
			wTo := wFrom.Add(window)
			if wTo.After(now) {
				wTo = now
			}
			series, err := c.Metrics(ctx, s.ID, fullRangeStart(wFrom, wTo, window), wTo, Step)
			if hetzner.IsNotFound(err) {
				res.Warnings = append(res.Warnings, fmt.Sprintf("server %s (%d) disappeared during sync", s.Name, s.ID))
				break
			}
			if err != nil {
				return res, wrap(project, c, err)
			}
			n, err := st.InsertSeries(project, s.ID, series)
			if err != nil {
				return res, err
			}
			res.Samples += n
		}
	}

	if err := rateCheck(project, c); err != nil {
		return res, err
	}
	boxes, err := c.StorageBoxes(ctx)
	switch {
	case hetzner.IsForbidden(err) || hetzner.IsNotFound(err):
		res.Warnings = append(res.Warnings, fmt.Sprintf("storage boxes not readable with this token: %v", err))
	case err != nil:
		return res, wrap(project, c, err)
	}
	for _, b := range boxes {
		for metric, v := range map[string]int64{
			"storage.used_bytes":      b.UsedBytes,
			"storage.data_bytes":      b.DataBytes,
			"storage.snapshots_bytes": b.SnapshotBytes,
			"storage.capacity_bytes":  b.CapacityBytes,
		} {
			if err := st.InsertSnapshot(project, "storage_box", b.Name, metric, now, float64(v)); err != nil {
				return res, err
			}
		}
	}
	return res, nil
}

// fullRangeStart moves a short request's start back by whole steps, so it
// covers (almost) a full window. Hetzner computes a sample differently for
// short ranges (up to about 30 minutes: rates over a few seconds, spiky) than
// for long ones (2 hours and more: smoother); asking for long ranges only
// keeps every stored sample comparable. Staying on the grid of from keeps the
// timestamps of the stored samples; those already stored are skipped.
func fullRangeStart(from, to time.Time, window time.Duration) time.Time {
	short := window - to.Sub(from)
	if short <= 0 {
		return from
	}
	return from.Add(-(short / Step) * Step)
}

func rateCheck(project string, c *hetzner.Client) error {
	if c.Rate.Limit > 0 && c.Rate.Remaining < MinRemaining {
		return rateErr(project, c)
	}
	return nil
}

func rateErr(project string, c *hetzner.Client) error {
	return fmt.Errorf("rate limit low (remaining %d, resets %s); stopped, rows so far are kept",
		c.Rate.Remaining, c.Rate.Reset.Local().Format("15:04"))
}

func wrap(project string, c *hetzner.Client, err error) error {
	switch {
	case hetzner.IsRateLimited(err):
		return rateErr(project, c)
	case hetzner.IsUnauthorized(err):
		return fmt.Errorf("token rejected by Hetzner; run: hcloud-metrics auth set %s", project)
	}
	return err
}
