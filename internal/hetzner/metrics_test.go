package hetzner

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestMetricsChunks(t *testing.T) {
	end := time.Now().UTC().Truncate(time.Minute)
	start := end.Add(-998 * time.Minute) // two windows of 499 steps (500 points incl. both edges)
	var windows [][2]time.Time
	srv := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/servers/7/metrics" {
			t.Errorf("path %s", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("step") != "60" || q.Get("type") != "cpu,disk,network" {
			t.Errorf("query %v", q)
		}
		s, err1 := time.Parse(time.RFC3339, q.Get("start"))
		e, err2 := time.Parse(time.RFC3339, q.Get("end"))
		if err1 != nil || err2 != nil {
			t.Fatalf("bad start/end: %v", q)
		}
		windows = append(windows, [2]time.Time{s, e})
		// one cpu sample at window end, one disk sample at window start
		fmt.Fprintf(w, `{"metrics":{"start":"%s","end":"%s","step":60,"time_series":{
		  "cpu":{"values":[[%d,"12.5"]]},
		  "disk.0.iops.read":{"values":[[%d,"3"]]}}}}`,
			q.Get("start"), q.Get("end"), e.Unix(), s.Unix())
	})
	series, err := testClient(srv.URL, "").Metrics(context.Background(), 7, start, end, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 2 {
		t.Fatalf("requests = %d, want 2", len(windows))
	}
	for _, w := range windows {
		if w[1].Sub(w[0]) > 499*time.Minute {
			t.Errorf("window %v..%v exceeds 500 samples", w[0], w[1])
		}
	}
	if !windows[0][0].Equal(start) || !windows[1][1].Equal(end) {
		t.Errorf("windows %v do not cover %v..%v", windows, start, end)
	}
	cpu := series["cpu"]
	if len(cpu) != 2 || cpu[0].Value != 12.5 || !cpu[0].TS.Before(cpu[1].TS) {
		t.Fatalf("cpu = %+v", cpu)
	}
	if len(series["disk.0.iops.read"]) != 2 {
		t.Fatalf("disk = %+v", series["disk.0.iops.read"])
	}
}

func TestMetricsClampsTo30Days(t *testing.T) {
	now := time.Now().UTC()
	var first time.Time
	srv := fake(t, func(w http.ResponseWriter, r *http.Request) {
		s, _ := time.Parse(time.RFC3339, r.URL.Query().Get("start"))
		if first.IsZero() {
			first = s
		}
		fmt.Fprint(w, `{"metrics":{"time_series":{}}}`)
	})
	_, err := testClient(srv.URL, "").Metrics(context.Background(), 1, now.Add(-40*24*time.Hour), now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if first.Before(now.Add(-30*24*time.Hour - time.Minute)) {
		t.Fatalf("first start %v is older than 30 days", first)
	}
}

func TestMetricsDeduplicatesWindowEdges(t *testing.T) {
	end := time.Now().UTC().Truncate(time.Minute)
	start := end.Add(-998 * time.Minute)
	edge := start.Add(499 * time.Minute)
	srv := fake(t, func(w http.ResponseWriter, r *http.Request) {
		// both windows report the shared edge sample
		fmt.Fprintf(w, `{"metrics":{"time_series":{"cpu":{"values":[[%d,"1"]]}}}}`, edge.Unix())
	})
	series, err := testClient(srv.URL, "").Metrics(context.Background(), 1, start, end, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(series["cpu"]) != 1 {
		t.Fatalf("edge sample duplicated: %+v", series["cpu"])
	}
}
