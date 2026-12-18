package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// projectAPI is a fake Hetzner project: servers JSON, storage boxes JSON and a
// cpu value returned for every metrics call.
type projectAPI struct {
	servers, volumes, fips, boxes string
	cpu                           string
	goneMetrics                   map[string]bool
}

func (p projectAPI) handler(t *testing.T) http.HandlerFunc {
	or := func(s, def string) string {
		if s == "" {
			return def
		}
		return s
	}
	page := `,"meta":{"pagination":{"next_page":null}}}`
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("RateLimit-Limit", "3600")
		w.Header().Set("RateLimit-Remaining", "3000")
		switch r.URL.Path {
		case "/servers":
			fmt.Fprint(w, `{"servers":`+or(p.servers, "[]")+page)
		case "/volumes":
			fmt.Fprint(w, `{"volumes":`+or(p.volumes, "[]")+page)
		case "/floating_ips":
			fmt.Fprint(w, `{"floating_ips":`+or(p.fips, "[]")+page)
		case "/storage_boxes":
			fmt.Fprint(w, `{"storage_boxes":`+or(p.boxes, "[]")+page)
		default:
			if p.goneMetrics[r.URL.Path] {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"error":{"code":"not_found","message":"gone"}}`)
				return
			}
			fmt.Fprintf(w, `{"metrics":{"time_series":{
			  "cpu":{"values":[[1797508800,"%[1]s"],[1797508860,"%[1]s"]]},
			  "disk.0.bandwidth.write":{"values":[[1797508800,"2000000"]]},
			  "network.0.bandwidth.out":{"values":[[1797508800,"1500"]]}}}}`, or(p.cpu, "10"))
		}
	}
}

const web7 = `[{"id":7,"name":"myapp-staging-1","status":"running","server_type":{"cores":2},
  "labels":{"env":"staging","app":"myapp"},"included_traffic":20000000000000,"outgoing_traffic":12300000000}]`

func TestStatusFlagsHighCPU(t *testing.T) {
	env := testEnv(t, projectAPI{servers: web7, cpu: "180"}.handler(t))
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "status", "myapp-staging")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"myapp-staging-1", "90.0%", "2.0 MB/s", "12.3 GB / 20.0 TB", "FLAGS", "cpu p95 90.0%", "no RAM metric"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestStatusNoServers(t *testing.T) {
	env := testEnv(t, projectAPI{boxes: `[{"id":9,"name":"backup","storage_box_type":{"size":1000},"stats":{"size":850}}]`}.handler(t))
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "status")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"no servers", "backup", "85%", "storage box 85% full"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestStatusFloatingIPTarget(t *testing.T) {
	env := testEnv(t, projectAPI{
		servers: web7,
		fips:    `[{"id":1,"name":"main","ip":"203.0.113.5","server":7}]`,
		volumes: `[{"id":2,"name":"data","size":50,"server":7},{"id":3,"name":"old","size":10,"server":null}]`,
	}.handler(t))
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "status", "myapp-staging")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "203.0.113.5") || !regexpLine(out, "203.0.113.5", "myapp-staging-1") {
		t.Errorf("floating ip target missing:\n%s", out)
	}
	if !regexpLine(out, "data", "myapp-staging-1") || !regexpLine(out, "old", "detached") {
		t.Errorf("volume attachment missing:\n%s", out)
	}
}

// regexpLine reports whether one output line contains both a and b.
func regexpLine(out, a, b string) bool {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, a) && strings.Contains(l, b) {
			return true
		}
	}
	return false
}

func TestStatusServerGoneDuringStatus(t *testing.T) {
	env := testEnv(t, projectAPI{servers: web7, goneMetrics: map[string]bool{"/servers/7/metrics": true}}.handler(t))
	register(t, env, "myapp-staging", "t")
	out, errOut, err := run(t, env, "", "status")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out, "myapp-staging-1") || !strings.Contains(errOut, "disappeared") {
		t.Fatalf("out=%s err=%s", out, errOut)
	}
}

func TestStatusJSON(t *testing.T) {
	env := testEnv(t, projectAPI{servers: web7, cpu: "40"}.handler(t))
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "status", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		CollectedAt string `json:"collected_at"`
		Projects    []struct {
			Name    string `json:"name"`
			Servers []struct {
				Name string `json:"name"`
				CPU  struct {
					Avg float64 `json:"avg"`
				} `json:"cpu"`
			} `json:"servers"`
			Volumes      []any `json:"volumes"`
			FloatingIPs  []any `json:"floating_ips"`
			StorageBoxes []any `json:"storage_boxes"`
			Flags        []any `json:"flags"`
		} `json:"projects"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if got.CollectedAt == "" || len(got.Projects) != 1 || got.Projects[0].Servers[0].CPU.Avg != 20 {
		t.Fatalf("parsed = %+v", got)
	}
}

func TestStatusProjectErrorContinues(t *testing.T) {
	env := testEnv(t, projectAPI{servers: web7}.handler(t))
	register(t, env, "myapp-staging", "t")
	env.registry().Add("shop-staging") // no token
	out, errOut, err := run(t, env, "", "status")
	if err == nil {
		t.Fatal("want exit error when a project fails")
	}
	if !strings.Contains(out, "myapp-staging-1") || !strings.Contains(errOut, "ERROR shop-staging") {
		t.Fatalf("out=%s err=%s", out, errOut)
	}
}

func TestStatusMetricsErrorIsAWarning(t *testing.T) {
	api := projectAPI{servers: web7, volumes: `[{"id":2,"name":"data","size":50,"server":7}]`}
	env := testEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/servers/7/metrics" {
			w.WriteHeader(503)
			fmt.Fprint(w, `{"error":{"code":"unavailable","message":"try later"}}`)
			return
		}
		api.handler(t)(w, r)
	})
	register(t, env, "myapp-staging", "t")
	out, errOut, err := run(t, env, "", "status")
	if err != nil {
		t.Fatalf("err = %v (a metrics failure of one server must not fail the project)", err)
	}
	if !regexpLine(out, "data", "myapp-staging-1") || !strings.Contains(errOut, "try later") {
		t.Fatalf("out=%s\nerr=%s", out, errOut)
	}
}

func TestStatusRejectsWindowOutsideRange(t *testing.T) {
	env := testEnv(t, projectAPI{servers: web7}.handler(t))
	register(t, env, "myapp-staging", "t")
	for _, w := range []string{"0s", "30s", "721h"} {
		if _, _, err := run(t, env, "", "status", "--window", w); err == nil || !strings.Contains(err.Error(), "--window") {
			t.Errorf("--window %s: err = %v, want a --window error", w, err)
		}
	}
}

func TestStatusLongWindowCostsOneMetricsRequest(t *testing.T) {
	calls := 0
	api := projectAPI{servers: web7}.handler(t)
	env := testEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/metrics") {
			calls++
		}
		api(w, r)
	})
	register(t, env, "myapp-staging", "t")
	if _, _, err := run(t, env, "", "status", "--window", "24h"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("metrics requests = %d, want 1 (step must grow with the window)", calls)
	}
}

func TestStatusNoSamplesShowsDashNotZero(t *testing.T) {
	api := projectAPI{servers: web7}.handler(t)
	env := testEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/metrics") {
			fmt.Fprint(w, `{"metrics":{"time_series":{}}}`)
			return
		}
		api(w, r)
	})
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "status")
	if err != nil {
		t.Fatal(err)
	}
	if regexpLine(out, "myapp-staging-1", "0.0%") {
		t.Fatalf("no samples must not look like an idle server:\n%s", out)
	}
}

func TestStatusExplainsCPUScale(t *testing.T) {
	env := testEnv(t, projectAPI{servers: web7, cpu: "180"}.handler(t))
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "status")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "VCPUS") || !regexpLine(out, "myapp-staging-1", "90.0%") || !strings.Contains(out, "Hetzner console") {
		t.Fatalf("CPU scale not explained:\n%s", out)
	}
	out, _, err = run(t, env, "", "status", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Projects []struct {
			Servers []struct {
				CPU struct {
					Avg float64 `json:"avg"`
				} `json:"cpu"`
				CPUHetzner struct {
					Avg float64 `json:"avg"`
				} `json:"cpu_hetzner"`
			} `json:"servers"`
		} `json:"projects"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if s := got.Projects[0].Servers[0]; s.CPU.Avg != 90 || s.CPUHetzner.Avg != 180 {
		t.Fatalf("cpu = %v, cpu_hetzner = %v; want 90 and 180", s.CPU.Avg, s.CPUHetzner.Avg)
	}
}

const rotating = `[{"id":7,"name":"myapp-staging-1","status":"running","server_type":{"cores":2},"labels":{"app":"myapp"}},
  {"id":8,"name":"myapp-staging-20261218-1200","status":"running","server_type":{"cores":2},"labels":{"app":"myapp-pending"}}]`

func TestStatusSelectorAndActiveServer(t *testing.T) {
	calls := map[string]int{}
	api := projectAPI{servers: rotating, fips: `[{"id":1,"name":"main","ip":"203.0.113.5","server":7}]`}.handler(t)
	env := testEnv(t, func(w http.ResponseWriter, r *http.Request) {
		calls[r.URL.Path]++
		api(w, r)
	})
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "status", "-l", "app=myapp")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "myapp-staging-20261218-1200") || !strings.Contains(out, "myapp-staging-1") {
		t.Fatalf("selector not applied:\n%s", out)
	}
	if calls["/servers/8/metrics"] != 0 {
		t.Errorf("metrics fetched for a server the selector excludes")
	}
	if !strings.Contains(out, "ACTIVE") || !regexpLine(out, "myapp-staging-1  ", "203.0.113.5") {
		t.Fatalf("active server not marked:\n%s", out)
	}
	if _, _, err := run(t, env, "", "status", "-l", "app=="); err == nil || !strings.Contains(err.Error(), "--selector") {
		t.Fatalf("bad selector: err = %v", err)
	}
}
