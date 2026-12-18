package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncErrorNamesProjectOnce(t *testing.T) {
	env := testEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		fmt.Fprint(w, `{"error":{"code":"server_error","message":"boom"}}`)
	})
	register(t, env, "myapp-staging", "t")
	_, errOut, err := run(t, env, "", "sync")
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Count(errOut, "myapp-staging") != 1 || !strings.Contains(errOut, "boom") {
		t.Fatalf("stderr should name the project once:\n%s", errOut)
	}
}

func TestSyncJSON(t *testing.T) {
	env := testEnv(t, projectAPI{servers: web7}.handler(t))
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "sync", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Projects []struct {
			Project string `json:"project"`
			Servers int    `json:"servers"`
			Samples int    `json:"samples"`
		} `json:"projects"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if len(got.Projects) != 1 || got.Projects[0].Project != "myapp-staging" || got.Projects[0].Servers != 1 || got.Projects[0].Samples == 0 {
		t.Fatalf("parsed = %+v", got)
	}
}

func TestSyncJSONIgnoresVerbose(t *testing.T) {
	env := testEnv(t, projectAPI{servers: web7}.handler(t))
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "sync", "-v", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid([]byte(out)) {
		t.Fatalf("not JSON:\n%s", out)
	}
}

func TestSyncLogFileRotatesAndStampsLines(t *testing.T) {
	env := testEnv(t, projectAPI{servers: web7}.handler(t))
	register(t, env, "myapp-staging", "t")
	log := filepath.Join(env.Home, "sync.log")
	os.WriteFile(log, bytes.Repeat([]byte("x"), 2<<20), 0o600)
	out, _, err := run(t, env, "", "sync", "-v", "--log-file", log)
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Fatalf("stdout should stay empty with --log-file: %q", out)
	}
	if fi, err := os.Stat(log + ".1"); err != nil || fi.Size() != 2<<20 {
		t.Fatalf("old log not rotated: %v", err)
	}
	b, _ := os.ReadFile(log)
	if !strings.HasPrefix(string(b), "2026-12-18T12:00:00Z myapp-staging: 1 servers") {
		t.Fatalf("log = %q", b)
	}
}
