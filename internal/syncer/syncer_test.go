package syncer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
	"github.com/michaelklapper/hcloud-metrics/internal/store"
)

// fakeHetzner serves /servers, /servers/{id}/metrics and /storage_boxes.
type fakeHetzner struct {
	mu        sync.Mutex
	servers   []map[string]any
	fips      string         // floating_ips JSON array, "" = none
	gone      map[int64]bool // metrics answer 404
	remaining string         // RateLimit-Remaining header, "" = none
	budget    int            // if > 0: remaining requests, minus 1 per request
	windows   map[int64][][2]time.Time
}

func (f *fakeHetzner) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("non-GET request %s %s", r.Method, r.URL)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.budget > 0 {
			f.budget--
			f.remaining = fmt.Sprint(f.budget)
		}
		if f.remaining != "" {
			w.Header().Set("RateLimit-Limit", "3600")
			w.Header().Set("RateLimit-Remaining", f.remaining)
			w.Header().Set("RateLimit-Reset", fmt.Sprint(time.Now().Add(time.Hour).Unix()))
		}
		switch {
		case r.URL.Path == "/servers":
			json.NewEncoder(w).Encode(map[string]any{"servers": f.servers, "meta": map[string]any{"pagination": map[string]any{"next_page": nil}}})
		case r.URL.Path == "/floating_ips":
			fips := f.fips
			if fips == "" {
				fips = "[]"
			}
			fmt.Fprint(w, `{"floating_ips":`+fips+`,"meta":{"pagination":{"next_page":null}}}`)
		case r.URL.Path == "/storage_boxes":
			fmt.Fprint(w, `{"storage_boxes":[{"id":9,"name":"backup","storage_box_type":{"size":1000},"stats":{"size":100,"size_data":80,"size_snapshots":20}}],"meta":{"pagination":{"next_page":null}}}`)
		case strings.HasPrefix(r.URL.Path, "/servers/") && strings.HasSuffix(r.URL.Path, "/metrics"):
			var id int64
			fmt.Sscanf(r.URL.Path, "/servers/%d/metrics", &id)
			if f.gone[id] {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"error":{"code":"not_found","message":"server not found"}}`)
				return
			}
			q := r.URL.Query()
			s, _ := time.Parse(time.RFC3339, q.Get("start"))
			e, _ := time.Parse(time.RFC3339, q.Get("end"))
			if f.windows == nil {
				f.windows = map[int64][][2]time.Time{}
			}
			f.windows[id] = append(f.windows[id], [2]time.Time{s, e})
			fmt.Fprintf(w, `{"metrics":{"time_series":{"cpu":{"values":[[%d,"10"],[%d,"20"]]}}}}`, s.Unix(), e.Unix())
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(500)
		}
	}
}

func server(id int64, name string) map[string]any {
	return map[string]any{"id": id, "name": name, "status": "running", "server_type": map[string]any{"cores": 2},
		"labels": map[string]string{"app": "myapp"}, "included_traffic": 1000, "ingoing_traffic": 10, "outgoing_traffic": 20}
}

func setup(t *testing.T, f *fakeHetzner) (*hetzner.Client, *store.Store) {
	t.Helper()
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	c := hetzner.New("tok")
	c.CloudBase, c.BoxBase = srv.URL, srv.URL
	st, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return c, st
}

func TestSyncFirstRunBackfills30Days(t *testing.T) {
	f := &fakeHetzner{servers: []map[string]any{server(1, "a")}}
	c, st := setup(t, f)
	now := time.Now().UTC().Truncate(time.Minute)
	res, err := Sync(context.Background(), "p", c, st, now)
	if err != nil {
		t.Fatal(err)
	}
	ws := f.windows[1]
	if len(ws) == 0 {
		t.Fatal("no metrics requested")
	}
	if ws[0][0].Before(now.Add(-hetzner.Retention)) || ws[0][0].After(now.Add(-hetzner.Retention+time.Hour)) {
		t.Fatalf("backfill starts %v, want ≈ now-30d", ws[0][0])
	}
	if !ws[len(ws)-1][1].Equal(now) {
		t.Fatalf("backfill ends %v, want %v", ws[len(ws)-1][1], now)
	}
	if res.Servers != 1 || res.Samples == 0 {
		t.Fatalf("Result = %+v", res)
	}
	snaps, _ := st.Snapshots("p", "storage_box", now.Add(-time.Minute), now)
	if len(snaps) != 4 {
		t.Fatalf("storage box snapshots = %+v, want 4 metrics", snaps)
	}
	traffic, _ := st.Snapshots("p", "traffic", now.Add(-time.Minute), now)
	if len(traffic) != 3 {
		t.Fatalf("traffic snapshots = %+v, want 3 metrics", traffic)
	}
}

func TestSyncResumesFromLastSample(t *testing.T) {
	f := &fakeHetzner{servers: []map[string]any{server(1, "a")}}
	c, st := setup(t, f)
	now := time.Now().UTC().Truncate(time.Minute)
	if _, err := Sync(context.Background(), "p", c, st, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.windows = nil
	if _, err := Sync(context.Background(), "p", c, st, now); err != nil {
		t.Fatal(err)
	}
	// Hetzner smooths short ranges (≤ 30 min) differently from long ones
	// (≥ 2 h): an incremental run still asks for a full window, on the grid
	// of the stored samples, so history stays comparable; one request.
	ws := f.windows[1]
	wantFrom := now.Add(-time.Hour + time.Minute).Add(-440 * time.Minute)
	if len(ws) != 1 || !ws[0][0].Equal(wantFrom) || !ws[0][1].Equal(now) {
		t.Fatalf("second run windows = %v, want one [%v, %v]", ws, wantFrom, now)
	}
}

func TestSyncServerGoneMidRun(t *testing.T) {
	f := &fakeHetzner{servers: []map[string]any{server(1, "old"), server(2, "new")}, gone: map[int64]bool{1: true}}
	c, st := setup(t, f)
	now := time.Now().UTC().Truncate(time.Minute)
	res, err := Sync(context.Background(), "p", c, st, now)
	if err != nil {
		t.Fatalf("Sync = %v, want nil (a vanished server is a warning)", err)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "old (1) disappeared during sync") {
		t.Fatalf("Warnings = %v", res.Warnings)
	}
	if _, ok, _ := st.LastSample("p", 2); !ok {
		t.Fatal("server 2 samples not stored")
	}
}

func TestSyncRateLimited(t *testing.T) {
	f := &fakeHetzner{servers: []map[string]any{server(1, "a")}, remaining: "10"}
	c, st := setup(t, f)
	now := time.Now().UTC().Truncate(time.Minute)
	_, err := Sync(context.Background(), "p", c, st, now)
	if err == nil || !strings.Contains(err.Error(), "rate limit low (remaining 10") {
		t.Fatalf("err = %v", err)
	}
	rows, _ := st.Servers("p", now.Add(-time.Hour), now)
	if len(rows) != 1 {
		t.Fatalf("servers stored before the stop: %+v", rows)
	}
}

func TestSyncMarksRotatedServerDeleted(t *testing.T) {
	f := &fakeHetzner{servers: []map[string]any{server(1, "a")}}
	c, st := setup(t, f)
	now := time.Now().UTC().Truncate(time.Minute)
	Sync(context.Background(), "p", c, st, now.Add(-time.Hour))
	f.servers = []map[string]any{server(2, "a")}
	if _, err := Sync(context.Background(), "p", c, st, now); err != nil {
		t.Fatal(err)
	}
	rows, _ := st.Servers("p", now.Add(-2*time.Hour), now)
	if len(rows) != 2 || rows[0].ID != 1 || rows[0].DeletedAt == nil {
		t.Fatalf("rows = %+v", rows)
	}
	if _, ok, _ := st.LastSample("p", 1); !ok {
		t.Fatal("deleted server's samples were lost")
	}
}

func TestSyncStopsMidBackfillAndKeepsWindows(t *testing.T) {
	// 30 days need ~87 windows; with 60 requests left, sync must stop when
	// fewer than 50 remain and keep what it already fetched
	f := &fakeHetzner{servers: []map[string]any{server(1, "a")}, budget: 60}
	c, st := setup(t, f)
	now := time.Now().UTC().Truncate(time.Minute)
	_, err := Sync(context.Background(), "p", c, st, now)
	if err == nil || !strings.Contains(err.Error(), "rate limit low") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.windows[1]); n == 0 || n > 12 {
		t.Fatalf("metrics requests = %d, want a few before stopping", n)
	}
	last, ok, _ := st.LastSample("p", 1)
	if !ok {
		t.Fatal("fetched windows were not stored")
	}
	// the next run resumes after what was stored
	f.budget, f.windows = 0, nil
	f.remaining = "3000" // budget recovered (Hetzner always sends the header)
	if _, err := Sync(context.Background(), "p", c, st, now); err != nil {
		t.Fatal(err)
	}
	if got := f.windows[1][0][0]; !got.Equal(last.Add(Step)) {
		t.Fatalf("resume starts %v, want %v", got, last.Add(Step))
	}
}

func TestSyncRecordsFloatingIPTarget(t *testing.T) {
	f := &fakeHetzner{servers: []map[string]any{server(1, "a")}, fips: `[{"id":5,"name":"main","ip":"203.0.113.5","server":1},{"id":6,"name":"spare","ip":"203.0.113.6","server":null}]`}
	c, st := setup(t, f)
	now := time.Now().UTC().Truncate(time.Minute)
	if _, err := Sync(context.Background(), "p", c, st, now); err != nil {
		t.Fatal(err)
	}
	snaps, err := st.Snapshots("p", "floating_ip", now.Add(-time.Minute), now)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, s := range snaps {
		got[s.Resource] = s.Value
	}
	if len(got) != 2 || got["203.0.113.5"] != 1 || got["203.0.113.6"] != 0 {
		t.Fatalf("floating ip snapshots = %+v", snaps)
	}
}
