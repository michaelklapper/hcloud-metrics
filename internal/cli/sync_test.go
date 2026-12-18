package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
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
