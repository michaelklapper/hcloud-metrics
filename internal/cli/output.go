package cli

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/units"
)

// Table is the row form of a command's output (table and csv formats).
type Table struct {
	Columns []string
	Rows    [][]string
}

// Render writes t as an aligned table or CSV, or jsonValue as indented JSON.
func Render(w io.Writer, format string, t Table, jsonValue any) error {
	switch strings.ToLower(format) {
	case "table", "":
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		up := make([]string, len(t.Columns))
		for i, c := range t.Columns {
			up[i] = strings.ToUpper(c)
		}
		fmt.Fprintln(tw, strings.Join(up, "\t"))
		for _, r := range t.Rows {
			fmt.Fprintln(tw, strings.Join(r, "\t"))
		}
		return tw.Flush()
	case "csv":
		cw := csv.NewWriter(w)
		if err := cw.Write(t.Columns); err != nil {
			return err
		}
		if err := cw.WriteAll(t.Rows); err != nil {
			return err
		}
		return cw.Error()
	case "json":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(jsonValue)
	}
	return fmt.Errorf("unknown format %q (use one of: table, json, csv)", format)
}

// humanBytes formats a byte count with SI units (kB, MB, GB, TB).
func humanBytes(b float64) string { return units.Bytes(b) }

// humanRate formats bytes per second.
func humanRate(b float64) string { return humanBytes(b) + "/s" }

// zoneLabel names the local time zone at t, e.g. "CET (UTC+01:00)".
func zoneLabel(t time.Time) string {
	l := t.In(time.Local)
	name, _ := l.Zone()
	return name + " (UTC" + l.Format("-07:00") + ")"
}

func pct(v float64) string { return fmt.Sprintf("%.1f%%", v) }

func num(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }

var spanPart = regexp.MustCompile(`^(\d+)d(.*)$`)

// parseSpan accepts Go durations plus a leading day count: 30d, 12h, 1d12h, 90m.
func parseSpan(s string) (time.Duration, error) {
	var d time.Duration
	rest := s
	if m := spanPart.FindStringSubmatch(s); m != nil {
		days, _ := strconv.Atoi(m[1])
		d = time.Duration(days) * 24 * time.Hour
		rest = m[2]
	}
	if rest != "" {
		x, err := time.ParseDuration(rest)
		if err != nil {
			return 0, fmt.Errorf("invalid span %q: use e.g. 30d, 12h, 90m", s)
		}
		d += x
	}
	if d <= 0 {
		return 0, fmt.Errorf("invalid span %q: must be positive, e.g. 30d, 12h, 90m", s)
	}
	return d, nil
}
