package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRenderFormats(t *testing.T) {
	tbl := Table{Columns: []string{"a", "b"}, Rows: [][]string{{"1", "long value"}, {"22", "x"}}}
	value := map[string]any{"rows": 2}

	var buf bytes.Buffer
	if err := Render(&buf, "table", tbl, value); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "A ") || strings.Index(lines[1], "long") != strings.Index(lines[0], "B") {
		t.Fatalf("table not aligned:\n%s", buf.String())
	}

	buf.Reset()
	if err := Render(&buf, "csv", tbl, value); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(buf.String(), "a,b\n1,long value\n") {
		t.Fatalf("csv = %q", buf.String())
	}

	buf.Reset()
	if err := Render(&buf, "json", tbl, value); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil || got["rows"] != 2.0 {
		t.Fatalf("json = %q (%v)", buf.String(), err)
	}

	if err := Render(&buf, "xml", tbl, value); err == nil || !strings.Contains(err.Error(), "table, json, csv") {
		t.Fatalf("xml err = %v", err)
	}
}

func TestParseSpan(t *testing.T) {
	cases := map[string]time.Duration{"30d": 720 * time.Hour, "12h": 12 * time.Hour, "90m": 90 * time.Minute, "1d12h": 36 * time.Hour}
	for in, want := range cases {
		got, err := parseSpan(in)
		if err != nil || got != want {
			t.Errorf("parseSpan(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"x", "", "-1d", "0d"} {
		if _, err := parseSpan(bad); err == nil {
			t.Errorf("parseSpan(%q) = nil error", bad)
		}
	}
}

func TestHumanBytes(t *testing.T) {
	cases := map[float64]string{0: "0 B", 999: "999 B", 1500: "1.5 kB", 1_200_000: "1.2 MB", 20e12: "20.0 TB"}
	for in, want := range cases {
		if got := humanBytes(in); got != want {
			t.Errorf("humanBytes(%v) = %q, want %q", in, got, want)
		}
	}
}
