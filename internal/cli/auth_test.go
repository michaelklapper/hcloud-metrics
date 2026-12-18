package cli

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/michaelklapper/hcloud-metrics/internal/creds"
)

func okAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("RateLimit-Limit", "3600")
	w.Header().Set("RateLimit-Remaining", "3599")
	fmt.Fprint(w, `{"servers":[],"meta":{"pagination":{"next_page":null}}}`)
}

func TestAuthSetFromStdin(t *testing.T) {
	env := testEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			t.Errorf("auth header %q", r.Header.Get("Authorization"))
		}
		okAPI(w, r)
	})
	out, errOut, err := run(t, env, "secret-token\n", "auth", "set", "myapp-staging")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out+errOut, "secret-token") {
		t.Fatalf("token echoed: %q %q", out, errOut)
	}
	tok, err := creds.Token("myapp-staging")
	if err != nil || tok != "secret-token" {
		t.Fatalf("stored token = %q, %v", tok, err)
	}
	list, _ := env.registry().List()
	if len(list) != 1 || list[0] != "myapp-staging" {
		t.Fatalf("registry = %v", list)
	}
}

func TestAuthSetRejected(t *testing.T) {
	env := testEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		fmt.Fprint(w, `{"error":{"code":"unauthorized","message":"unable to authenticate"}}`)
	})
	_, _, err := run(t, env, "bad\n", "auth", "set", "myapp-staging")
	if err == nil || !strings.Contains(err.Error(), "token rejected") || strings.Contains(err.Error(), "bad") {
		t.Fatalf("err = %v", err)
	}
	if _, err := creds.Token("myapp-staging"); !errors.Is(err, creds.ErrNoToken) {
		t.Fatalf("token stored despite rejection: %v", err)
	}
	if list, _ := env.registry().List(); len(list) != 0 {
		t.Fatalf("registered despite rejection: %v", list)
	}
}

func TestAuthSetEmptyToken(t *testing.T) {
	env := testEnv(t, okAPI)
	if _, _, err := run(t, env, "\n", "auth", "set", "myapp-staging"); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("err = %v", err)
	}
}

func TestAuthSetInvalidName(t *testing.T) {
	env := testEnv(t, okAPI)
	if _, _, err := run(t, env, "t\n", "auth", "set", "Myapp"); err == nil {
		t.Fatal("invalid name accepted")
	}
}

func TestAuthListMissingToken(t *testing.T) {
	env := testEnv(t, okAPI)
	register(t, env, "myapp-staging", "t")
	if err := env.registry().Add("shop-staging"); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, env, "", "auth", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "shop-staging") || !strings.Contains(out, "missing") {
		t.Fatalf("out = %q", out)
	}
	if !strings.Contains(out, "myapp-staging") || !strings.Contains(out, "3599") {
		t.Fatalf("out = %q", out)
	}
}

func TestAuthRemove(t *testing.T) {
	env := testEnv(t, okAPI)
	register(t, env, "myapp-staging", "t")
	if _, _, err := run(t, env, "", "auth", "remove", "myapp-staging"); err != nil {
		t.Fatal(err)
	}
	if _, err := creds.Token("myapp-staging"); !errors.Is(err, creds.ErrNoToken) {
		t.Fatalf("token still there: %v", err)
	}
	if list, _ := env.registry().List(); len(list) != 0 {
		t.Fatalf("still registered: %v", list)
	}
}

func TestUnknownProject(t *testing.T) {
	env := testEnv(t, okAPI)
	register(t, env, "myapp-staging", "t")
	_, _, err := run(t, env, "", "sync", "nope")
	if err == nil || !strings.Contains(err.Error(), "myapp-staging") {
		t.Fatalf("err = %v", err)
	}
}

func TestSyncCommand(t *testing.T) {
	env := testEnv(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/servers":
			fmt.Fprint(w, `{"servers":[{"id":1,"name":"web","status":"running","server_type":{"cores":2}}],"meta":{"pagination":{"next_page":null}}}`)
		case r.URL.Path == "/storage_boxes":
			fmt.Fprint(w, `{"storage_boxes":[],"meta":{"pagination":{"next_page":null}}}`)
		default:
			fmt.Fprint(w, `{"metrics":{"time_series":{"cpu":{"values":[[1797508800,"5"]]}}}}`)
		}
	})
	register(t, env, "myapp-staging", "t")
	out, _, err := run(t, env, "", "sync", "-v")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "myapp-staging") || !strings.Contains(out, "1 servers") {
		t.Fatalf("out = %q", out)
	}
}

func TestNoProjectsRegistered(t *testing.T) {
	env := testEnv(t, okAPI)
	_, _, err := run(t, env, "", "sync")
	if err == nil || !strings.Contains(err.Error(), "auth set") {
		t.Fatalf("err = %v", err)
	}
}

func TestTokenPastedAsProjectIsNotEchoed(t *testing.T) {
	tok := "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789AbCdEfGhIjKlMnOpQrStUvWxYz01"
	env := testEnv(t, okAPI)
	register(t, env, "myapp-staging", "t")
	for _, args := range [][]string{{"auth", "set", tok}, {"status", tok}, {"sync", strings.ToLower(tok)}} {
		out, errOut, err := run(t, env, "x\n", args...)
		all := out + errOut
		if err != nil {
			all += err.Error()
		}
		if strings.Contains(strings.ToLower(all), strings.ToLower(tok[:20])) {
			t.Errorf("%v echoed the token: %q", args[:2], all)
		}
	}
}

func TestAuthSetWithoutTerminalSaysWhereToRunIt(t *testing.T) {
	env := testEnv(t, okAPI)
	_, _, err := run(t, env, "", "auth", "set", "myapp-staging")
	if err == nil || !strings.Contains(err.Error(), "in a terminal window") {
		t.Fatalf("err = %v", err)
	}
}
