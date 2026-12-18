package schedule

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlistContent(t *testing.T) {
	b, err := Plist("/Users/me/go/bin/hcloud-metrics", "/Users/me/Library/Application Support/hcloud-metrics", 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var anyXML struct{ XMLName xml.Name }
	if err := xml.Unmarshal(b, &anyXML); err != nil || anyXML.XMLName.Local != "plist" {
		t.Fatalf("not a plist: %v\n%s", err, b)
	}
	s := string(b)
	for _, want := range []string{
		"<string>" + Label + "</string>",
		"<string>/Users/me/go/bin/hcloud-metrics</string>",
		"<string>sync</string>",
		"<string>--home</string>",
		"<string>/Users/me/Library/Application Support/hcloud-metrics</string>",
		"<integer>900</integer>",
		"<key>RunAtLoad</key>",
		"<string>--log-file</string>",
		"<string>/Users/me/Library/Application Support/hcloud-metrics/sync.log</string>",
		"<string>-v</string>",
		"/Users/me/Library/Application Support/hcloud-metrics/launchd.log",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("plist lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(strings.ToUpper(s), "TOKEN") || strings.Contains(s, "EnvironmentVariables") {
		t.Errorf("plist must not carry tokens or env vars:\n%s", s)
	}
}

func TestPlistEscapes(t *testing.T) {
	b, err := Plist("/tmp/a&b/hcloud-metrics", "/tmp/<home>", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "a&b") || !strings.Contains(string(b), "a&amp;b") {
		t.Fatalf("not escaped:\n%s", b)
	}
}

func TestCheckBinaryRefusesGoRun(t *testing.T) {
	err := CheckBinary("/var/folders/xy/T/go-build123456/b001/exe/hcloud-metrics")
	if err == nil || !strings.Contains(err.Error(), "make install") {
		t.Fatalf("err = %v", err)
	}
	if err := CheckBinary("/Users/me/go/bin/hcloud-metrics"); err != nil {
		t.Fatalf("installed binary refused: %v", err)
	}
}

func TestRotateLog(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "sync.log")
	os.WriteFile(log, []byte("small\n"), 0o600)
	if err := RotateLog(log, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(log + ".1"); err == nil {
		t.Fatal("rotated a log below the limit")
	}
	os.WriteFile(log+".1", []byte("older\n"), 0o600)
	os.WriteFile(log, []byte(strings.Repeat("x", 200)), 0o600)
	if err := RotateLog(log, 100); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(log + ".1"); len(b) != 200 {
		t.Fatalf("sync.log.1 = %d bytes, want the 200-byte log", len(b))
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("old log still in place")
	}
	if err := RotateLog(filepath.Join(dir, "missing.log"), 100); err != nil {
		t.Fatalf("missing log: %v", err)
	}
}

func TestStableBinary(t *testing.T) {
	prefix := t.TempDir()
	cellar := filepath.Join(prefix, "Cellar", "hcloud-metrics", "0.2.0", "bin", "hcloud-metrics")
	link := filepath.Join(prefix, "bin", "hcloud-metrics")
	os.MkdirAll(filepath.Dir(cellar), 0o755)
	os.MkdirAll(filepath.Dir(link), 0o755)
	os.WriteFile(cellar, nil, 0o755)
	os.Symlink(cellar, link)
	if got := StableBinary(cellar); got != link {
		t.Fatalf("StableBinary(cellar) = %s, want %s (survives brew upgrade)", got, link)
	}
	if got := StableBinary("/Users/me/go/bin/hcloud-metrics"); got != "/Users/me/go/bin/hcloud-metrics" {
		t.Fatalf("non-brew path changed: %s", got)
	}
}
