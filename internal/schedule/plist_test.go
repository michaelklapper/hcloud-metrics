package schedule

import (
	"encoding/xml"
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
		"/Users/me/Library/Application Support/hcloud-metrics/sync.log",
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
