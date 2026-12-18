package cli

import (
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
