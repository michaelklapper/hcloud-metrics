package creds

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestTokenRoundTrip(t *testing.T) {
	keyring.MockInit()
	if err := SetToken("myapp-staging", "t1"); err != nil {
		t.Fatal(err)
	}
	got, err := Token("myapp-staging")
	if err != nil {
		t.Fatal(err)
	}
	if got != "t1" {
		t.Fatalf("Token = %q, want t1", got)
	}
	if err := DeleteToken("myapp-staging"); err != nil {
		t.Fatal(err)
	}
	if _, err := Token("myapp-staging"); !errors.Is(err, ErrNoToken) {
		t.Fatalf("after delete: err = %v, want ErrNoToken", err)
	}
}

func TestTokenMissing(t *testing.T) {
	keyring.MockInit()
	_ = SetToken("other", "t1")
	_, err := Token("myapp-staging")
	if !errors.Is(err, ErrNoToken) {
		t.Fatalf("err = %v, want ErrNoToken", err)
	}
	if !strings.Contains(err.Error(), "auth set myapp-staging") {
		t.Fatalf("error should tell how to fix it: %v", err)
	}
	if strings.Contains(err.Error(), "t1") {
		t.Fatalf("error leaks a token: %v", err)
	}
}

func TestValidProjectName(t *testing.T) {
	for _, ok := range []string{"myapp-staging", "shop-production", "a"} {
		if err := ValidProjectName(ok); err != nil {
			t.Errorf("ValidProjectName(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "Myapp", "a b", "../x", "-x"} {
		if err := ValidProjectName(bad); err == nil {
			t.Errorf("ValidProjectName(%q) = nil, want error", bad)
		}
	}
}

func TestHomePrecedence(t *testing.T) {
	base := t.TempDir()
	flagDir := filepath.Join(base, "flag")
	envDir := filepath.Join(base, "env")
	cfgDir := filepath.Join(base, "cfg")
	t.Setenv("HCLOUD_METRICS_HOME", envDir)
	t.Setenv("HOME", cfgDir) // os.UserConfigDir uses $HOME on darwin
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(cfgDir, ".config"))

	got, err := Home(flagDir)
	if err != nil || got != flagDir {
		t.Fatalf("Home(flag) = %q, %v; want %q", got, err, flagDir)
	}
	assertDir0700(t, flagDir)

	got, err = Home("")
	if err != nil || got != envDir {
		t.Fatalf("Home(env) = %q, %v; want %q", got, err, envDir)
	}

	t.Setenv("HCLOUD_METRICS_HOME", "")
	got, err = Home("")
	if err != nil {
		t.Fatal(err)
	}
	ucd, _ := os.UserConfigDir()
	if want := filepath.Join(ucd, "hcloud-metrics"); got != want {
		t.Fatalf("Home(default) = %q, want %q", got, want)
	}
	assertDir0700(t, got)
}

func assertDir0700(t *testing.T, dir string) {
	t.Helper()
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("%s: mode %v, want dir 0700", dir, fi.Mode())
	}
}

func TestValidProjectNameDoesNotEchoTokens(t *testing.T) {
	tok := "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789AbCdEfGhIjKlMnOpQrStUvWxYz01"
	err := ValidProjectName(tok)
	if err == nil || strings.Contains(err.Error(), tok) || strings.Contains(err.Error(), tok[:20]) {
		t.Fatalf("err = %v", err)
	}
}

func TestHomeLeavesExistingDirPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Home(dir); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(dir)
	if fi.Mode().Perm() != 0o755 {
		t.Fatalf("existing dir changed to %v", fi.Mode().Perm())
	}
}

func TestKeychainErrorsSayWhatToDo(t *testing.T) {
	keyring.MockInitWithError(errors.New("exit status 36"))
	defer keyring.MockInit()
	_, rerr := Token("myapp-staging")
	werr := SetToken("myapp-staging", "t")
	derr := DeleteToken("myapp-staging")
	for name, err := range map[string]error{"read": rerr, "write": werr, "delete": derr} {
		if err == nil {
			t.Fatalf("%s: want error", name)
		}
		for _, want := range []string{"Keychain", "exit status 36", "security unlock-keychain", "Always Allow"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s error lacks %q: %v", name, want, err)
			}
		}
	}
}
