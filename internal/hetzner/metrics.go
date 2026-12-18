package hetzner

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"time"
)

const (
	// Retention is how far back Hetzner keeps server metrics.
	Retention = 30 * 24 * time.Hour
	// MaxSamples is the most samples Hetzner returns per series and request.
	MaxSamples = 500
)

type metricsJSON struct {
	Metrics struct {
		TimeSeries map[string]struct {
			Values [][2]any `json:"values"`
		} `json:"time_series"`
	} `json:"metrics"`
}

// Metrics fetches cpu, disk and network series for a server between start and
// end at the given step. Start is clamped to Hetzner's 30-day retention, and
// the range is split so no request asks for more than MaxSamples samples.
func (c *Client) Metrics(ctx context.Context, serverID int64, start, end time.Time, step time.Duration) (Series, error) {
	if step < time.Second {
		step = time.Minute
	}
	if oldest := time.Now().Add(-Retention); start.Before(oldest) {
		start = oldest.Add(time.Minute).Truncate(time.Minute)
	}
	out := Series{}
	window := (MaxSamples - 1) * step // both edges are returned: 499 steps = 500 points
	for from := start; from.Before(end); from = from.Add(window) {
		to := from.Add(window)
		if to.After(end) {
			to = end
		}
		q := url.Values{
			"type":  {"cpu,disk,network"},
			"start": {from.UTC().Format(time.RFC3339)},
			"end":   {to.UTC().Format(time.RFC3339)},
			"step":  {strconv.Itoa(int(step / time.Second))},
		}
		var m metricsJSON
		if err := c.get(ctx, c.CloudBase, fmt.Sprintf("/servers/%d/metrics", serverID), q, &m); err != nil {
			return nil, err
		}
		for name, ts := range m.Metrics.TimeSeries {
			for _, v := range ts.Values {
				s, ok := parseSample(v)
				if ok {
					out[name] = append(out[name], s)
				}
			}
		}
	}
	for name, samples := range out {
		slices.SortFunc(samples, func(a, b Sample) int { return a.TS.Compare(b.TS) })
		out[name] = slices.CompactFunc(samples, func(a, b Sample) bool { return a.TS.Equal(b.TS) })
	}
	return out, nil
}

// parseSample reads Hetzner's [unix_ts, "value"] pairs.
func parseSample(v [2]any) (Sample, bool) {
	ts, ok := v[0].(float64)
	if !ok {
		return Sample{}, false
	}
	str, ok := v[1].(string)
	if !ok {
		return Sample{}, false
	}
	val, err := strconv.ParseFloat(str, 64)
	if err != nil {
		return Sample{}, false
	}
	return Sample{TS: time.Unix(int64(ts), 0).UTC(), Value: val}, true
}
