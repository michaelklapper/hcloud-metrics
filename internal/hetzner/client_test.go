package hetzner

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fake returns a test server whose handler also checks that every request is a
// GET carrying the bearer token.
func fake(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("%s %s: only GET is allowed", r.Method, r.URL)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization = %q", got)
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func testClient(cloud, box string) *Client {
	c := New("tok")
	c.CloudBase, c.BoxBase = cloud, box
	return c
}

func TestServersPaginates(t *testing.T) {
	srv := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/servers" {
			t.Errorf("path %s", r.URL.Path)
		}
		switch r.URL.Query().Get("page") {
		case "", "1":
			fmt.Fprint(w, `{"servers":[
			  {"id":1,"name":"a","status":"running","labels":{"env":"staging","app":"myapp"},
			   "server_type":{"name":"cx22","cores":2},"included_traffic":100,"ingoing_traffic":5,"outgoing_traffic":7,
			   "created":"2026-12-01T10:00:00+00:00"},
			  {"id":2,"name":"b","status":"running","labels":{},"server_type":{"cores":4}}],
			 "meta":{"pagination":{"page":1,"next_page":2}}}`)
		case "2":
			fmt.Fprint(w, `{"servers":[{"id":3,"name":"c","status":"off","server_type":{"cores":1}}],
			 "meta":{"pagination":{"page":2,"next_page":null}}}`)
		default:
			t.Errorf("unexpected page %q", r.URL.Query().Get("page"))
		}
	})
	got, err := testClient(srv.URL, "").Servers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d servers, want 3", len(got))
	}
	a := got[0]
	if a.Cores != 2 || a.Type != "cx22" || a.Labels["app"] != "myapp" || a.IncludedTraffic != 100 || a.IngoingTraffic != 5 || a.OutgoingTraffic != 7 || a.Created.IsZero() {
		t.Fatalf("server a parsed wrong: %+v", a)
	}
	if got[2].Name != "c" || got[2].Cores != 1 {
		t.Fatalf("page 2 parsed wrong: %+v", got[2])
	}
}

func TestStorageBoxesUsesBoxBase(t *testing.T) {
	cloud := fake(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("storage boxes must not hit the cloud API: %s", r.URL)
	})
	box := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/storage_boxes" {
			t.Errorf("path %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"storage_boxes":[{"id":9,"name":"backup","status":"active","labels":{"app":"myapp"},
		  "storage_box_type":{"size":1099511627776},
		  "stats":{"size":2000,"size_data":1500,"size_snapshots":500}}],
		  "meta":{"pagination":{"next_page":null}}}`)
	})
	got, err := testClient(cloud.URL, box.URL).StorageBoxes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := StorageBox{ID: 9, Name: "backup", Status: "active", Labels: map[string]string{"app": "myapp"},
		CapacityBytes: 1099511627776, UsedBytes: 2000, DataBytes: 1500, SnapshotBytes: 500}
	if len(got) != 1 || fmt.Sprint(got[0]) != fmt.Sprint(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestVolumesAndFloatingIPs(t *testing.T) {
	srv := fake(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/volumes":
			fmt.Fprint(w, `{"volumes":[{"id":5,"name":"data","size":50,"server":7,"labels":{}},{"id":6,"name":"spare","size":10,"server":null}],"meta":{"pagination":{"next_page":null}}}`)
		case "/floating_ips":
			fmt.Fprint(w, `{"floating_ips":[{"id":8,"name":"ip","ip":"203.0.113.4","server":7,"labels":{}}],"meta":{"pagination":{"next_page":null}}}`)
		default:
			t.Errorf("path %s", r.URL.Path)
		}
	})
	c := testClient(srv.URL, "")
	vols, err := c.Volumes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(vols) != 2 || vols[0].SizeGB != 50 || vols[0].ServerID == nil || *vols[0].ServerID != 7 || vols[1].ServerID != nil {
		t.Fatalf("volumes parsed wrong: %+v", vols)
	}
	fips, err := c.FloatingIPs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(fips) != 1 || fips[0].IP != "203.0.113.4" || fips[0].ServerID == nil || *fips[0].ServerID != 7 {
		t.Fatalf("floating ips parsed wrong: %+v", fips)
	}
}

func TestRateLimitHeaders(t *testing.T) {
	srv := fake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("RateLimit-Limit", "3600")
		w.Header().Set("RateLimit-Remaining", "42")
		w.Header().Set("RateLimit-Reset", "1800000000")
		fmt.Fprint(w, `{"servers":[],"meta":{"pagination":{"next_page":null}}}`)
	})
	c := testClient(srv.URL, "")
	if err := c.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.Rate.Remaining != 42 || c.Rate.Limit != 3600 || c.Rate.Reset.Unix() != 1800000000 {
		t.Fatalf("Rate = %+v", c.Rate)
	}
}

func TestErrors(t *testing.T) {
	cases := []struct {
		status int
		check  func(error) bool
		name   string
	}{
		{401, IsUnauthorized, "IsUnauthorized"},
		{404, IsNotFound, "IsNotFound"},
		{429, IsRateLimited, "IsRateLimited"},
	}
	for _, tc := range cases {
		srv := fake(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			fmt.Fprintf(w, `{"error":{"code":"x","message":"status %d"}}`, tc.status)
		})
		err := testClient(srv.URL, "").Ping(context.Background())
		if err == nil || !tc.check(err) {
			t.Errorf("%d: err = %v, want %s", tc.status, err, tc.name)
			continue
		}
		if strings.Contains(err.Error(), "tok") {
			t.Errorf("%d: error leaks token: %v", tc.status, err)
		}
		if !strings.Contains(err.Error(), fmt.Sprintf("status %d", tc.status)) {
			t.Errorf("%d: error lacks Hetzner message: %v", tc.status, err)
		}
	}
}
