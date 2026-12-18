package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/analyze"
	"github.com/michaelklapper/hcloud-metrics/internal/store"
	"github.com/spf13/cobra"
)

func init() { extraCommands = append(extraCommands, newHistoryCmd) }

// historySeries are the stored series history reports, with their JSON names.
var historySeries = []struct{ key, json, group string }{
	{"disk.0.bandwidth.read", "disk_read_bytes_per_s", "disk"},
	{"disk.0.bandwidth.write", "disk_write_bytes_per_s", "disk"},
	{"disk.0.iops.read", "disk_read_iops", "disk"},
	{"disk.0.iops.write", "disk_write_iops", "disk"},
	{"network.0.bandwidth.in", "net_in_bytes_per_s", "network"},
	{"network.0.bandwidth.out", "net_out_bytes_per_s", "network"},
}

type historyRow struct {
	Bucket   string               `json:"bucket"`
	Start    time.Time            `json:"start"`
	Server   string               `json:"server"`
	ServerID int64                `json:"server_id"`
	CPU      *statsJSON           `json:"cpu,omitempty"`
	Series   map[string]statsJSON `json:"series,omitempty"`
}

type historyEvent struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

type boxTrend struct {
	Name      string  `json:"name"`
	FirstUsed float64 `json:"first_used_bytes"`
	LastUsed  float64 `json:"last_used_bytes"`
	Capacity  float64 `json:"capacity_bytes,omitempty"`
}

type historyReport struct {
	Project      string         `json:"project"`
	TimeZone     string         `json:"time_zone"` // of bucket labels and table times; JSON times are UTC
	From         time.Time      `json:"from"`
	To           time.Time      `json:"to"`
	By           string         `json:"by"`
	Rows         []historyRow   `json:"rows"`
	Events       []historyEvent `json:"events"`
	Flags        []analyze.Flag `json:"flags"`
	StorageBoxes []boxTrend     `json:"storage_boxes"`
}

func newHistoryCmd(env *Env) *cobra.Command {
	var since, by, server, series string
	cmd := &cobra.Command{
		Use:   "history <project>",
		Short: "Summarize stored metrics per day or hour, across server rotations",
		Long: `Summarizes the local history (filled by "sync") per day or per hour. It does
not call Hetzner, so it also covers servers that were deleted in a rotation
and periods older than Hetzner's 30 days. Run "sync <project>" first for
up-to-date numbers.

Each row is one server in one day/hour:
  CPU            avg / p95 / max, percent of the whole server (all vCPUs;
                 the Hetzner console shows it multiplied by the vCPUs)
  DISK_R/W       p95 of disk read/write throughput
  IOPS_R/W       p95 of read/write operations per second
  NET_IN/OUT     p95 of public network throughput

Days and hours are in your Mac's time zone, named in the header (e.g. CET).
In -o json every timestamp is UTC ("…Z"); "bucket" is the local day/hour label
and "time_zone" names the zone.

EVENTS shows when servers were created (Hetzner's creation time) and the
window in which they were deleted (between the last sync that saw them and
the next one) — that is where a rotation happened. STORAGE shows how storage box usage moved.

FLAGS:
  cpu      a bucket's CPU p95 ≥ 80 %
  spike    a bucket's disk or network p95 is more than 3× the median p95
           of the whole range (Hetzner publishes no absolute disk/network
           limits per server type, so this is relative)
Hetzner has no RAM metric.`,
		Example: `  hcloud-metrics history myapp-staging
  hcloud-metrics history myapp-production --since 7d --by hour
  hcloud-metrics history myapp-staging --server myapp-staging-1 --series cpu
  hcloud-metrics history myapp-staging -o json`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeProjects(env),
		RunE: func(cmd *cobra.Command, args []string) error {
			span, err := parseSpan(since)
			if err != nil {
				return fmt.Errorf("--since: %w", err)
			}
			var size time.Duration
			switch by {
			case "day":
				size = 24 * time.Hour
			case "hour":
				size = time.Hour
			default:
				return fmt.Errorf("--by must be day or hour, not %q", by)
			}
			groups := map[string]bool{}
			for _, g := range strings.Split(series, ",") {
				g = strings.TrimSpace(g)
				if g != "cpu" && g != "disk" && g != "network" {
					return fmt.Errorf("--series: unknown %q (use cpu, disk, network)", g)
				}
				groups[g] = true
			}
			projects, err := projectsOrAll(args, env.registry())
			if err != nil {
				return err
			}
			st, err := env.openStore()
			if err != nil {
				return err
			}
			defer st.Close()

			to := env.Now().UTC()
			rep, err := buildHistory(st, projects[0], to.Add(-span), to, size, by, server, groups)
			if err != nil {
				return err
			}
			if len(rep.Rows) == 0 {
				fmt.Fprintf(env.Out, "no data stored for %s since %s; run: hcloud-metrics sync %s\n",
					rep.Project, rep.From.Local().Format("2006-01-02 15:04"), rep.Project)
				return nil
			}
			return renderHistory(env.Out, env.Format, rep)
		},
	}
	cmd.Flags().StringVar(&since, "since", "30d", "how far back, e.g. 30d, 7d, 12h")
	cmd.Flags().StringVar(&by, "by", "day", "bucket size: day or hour")
	cmd.Flags().StringVar(&server, "server", "", "only servers with this name (matches every server that carried it)")
	cmd.Flags().StringVar(&series, "series", "cpu,disk,network", "which metric groups to show")
	return cmd
}

func buildHistory(st *store.Store, project string, from, to time.Time, size time.Duration, by, serverName string, groups map[string]bool) (historyReport, error) {
	rep := historyReport{Project: project, TimeZone: zoneLabel(to), From: from.UTC(), To: to.UTC(), By: by, Rows: []historyRow{}, Events: []historyEvent{}, Flags: []analyze.Flag{}, StorageBoxes: []boxTrend{}}
	label := func(t time.Time) string {
		if size >= 24*time.Hour {
			return t.Format("2006-01-02")
		}
		return t.Format("2006-01-02 15:00")
	}
	servers, err := st.Servers(project, from, to)
	if err != nil {
		return rep, err
	}
	for _, s := range servers {
		if serverName != "" && s.Name != serverName {
			continue
		}
		name := fmt.Sprintf("%s (%d)", s.Name, s.ID)
		if !s.FirstSeen.Before(from) {
			rep.Events = append(rep.Events, historyEvent{At: s.FirstSeen, Text: name + " created"})
		}
		if s.DeletedAt != nil && !s.DeletedAt.Before(from) {
			// sync only notices a deletion on its next run: the server went
			// away between the last sync that saw it and the one that did not
			rep.Events = append(rep.Events, historyEvent{At: s.LastSeen, Text: fmt.Sprintf("%s deleted between %s and %s",
				name, s.LastSeen.Local().Format("2006-01-02 15:04"), s.DeletedAt.Local().Format("2006-01-02 15:04"))})
		}

		rows := map[time.Time]*historyRow{}
		row := func(start time.Time) *historyRow {
			r, ok := rows[start]
			if !ok {
				r = &historyRow{Bucket: label(start), Start: start.UTC(), Server: s.Name, ServerID: s.ID, Series: map[string]statsJSON{}}
				rows[start] = r
			}
			return r
		}
		if groups["cpu"] {
			smp, err := st.Samples(project, s.ID, "cpu", from, to)
			if err != nil {
				return rep, err
			}
			for _, b := range analyze.BucketBy(analyze.NormalizeCPU(smp, s.Cores), size, time.Local) {
				js := toJSON(b.Stats)
				row(b.Start).CPU = &js
				if f := analyze.CPUFlag(s.Name, b.Stats); f != nil {
					f.Reason = label(b.Start) + ": " + f.Reason
					rep.Flags = append(rep.Flags, *f)
				}
			}
		}
		for _, hs := range historySeries {
			if !groups[hs.group] {
				continue
			}
			smp, err := st.Samples(project, s.ID, hs.key, from, to)
			if err != nil {
				return rep, err
			}
			buckets := analyze.BucketBy(smp, size, time.Local)
			for _, b := range buckets {
				row(b.Start).Series[hs.json] = toJSON(b.Stats)
			}
			rep.Flags = append(rep.Flags, analyze.SpikeFlags(s.Name, hs.key, buckets)...)
		}
		for _, r := range rows {
			rep.Rows = append(rep.Rows, *r)
		}
	}
	slices.SortStableFunc(rep.Rows, func(a, b historyRow) int {
		if c := a.Start.Compare(b.Start); c != 0 {
			return c
		}
		return strings.Compare(a.Server, b.Server)
	})
	slices.SortFunc(rep.Events, func(a, b historyEvent) int { return a.At.Compare(b.At) })

	snaps, err := st.Snapshots(project, "storage_box", from, to)
	if err != nil {
		return rep, err
	}
	trend := map[string]*boxTrend{}
	var order []string
	for _, sn := range snaps {
		bt, ok := trend[sn.Resource]
		if !ok {
			bt = &boxTrend{Name: sn.Resource, FirstUsed: -1}
			trend[sn.Resource] = bt
			order = append(order, sn.Resource)
		}
		switch sn.Metric {
		case "storage.used_bytes":
			if bt.FirstUsed < 0 {
				bt.FirstUsed = sn.Value
			}
			bt.LastUsed = sn.Value
		case "storage.capacity_bytes":
			bt.Capacity = sn.Value
		}
	}
	for _, n := range order {
		bt := trend[n]
		bt.FirstUsed = max(bt.FirstUsed, 0)
		rep.StorageBoxes = append(rep.StorageBoxes, *bt)
		if f := analyze.StorageFlag(n, bt.LastUsed, bt.Capacity); f != nil {
			rep.Flags = append(rep.Flags, *f)
		}
	}
	return rep, nil
}

func renderHistory(w io.Writer, format string, rep historyReport) error {
	p95 := func(r historyRow, key string, f func(float64) string) string {
		if s, ok := r.Series[key]; ok {
			return f(s.P95)
		}
		return "-"
	}
	t := Table{Columns: []string{bucketColumn(rep.By), "server", "cpu_avg", "cpu_p95", "cpu_max", "disk_r_p95", "disk_w_p95", "iops_r/w_p95", "net_in_p95", "net_out_p95"}}
	for _, r := range rep.Rows {
		cpu := []string{"-", "-", "-"}
		if r.CPU != nil {
			cpu = []string{pct(r.CPU.Avg), pct(r.CPU.P95), pct(r.CPU.Max)}
		}
		row := append([]string{r.Bucket, fmt.Sprintf("%s (%d)", r.Server, r.ServerID)}, cpu...)
		row = append(row,
			p95(r, "disk_read_bytes_per_s", humanRate), p95(r, "disk_write_bytes_per_s", humanRate),
			p95(r, "disk_read_iops", num)+"/"+p95(r, "disk_write_iops", num),
			p95(r, "net_in_bytes_per_s", humanRate), p95(r, "net_out_bytes_per_s", humanRate))
		t.Rows = append(t.Rows, row)
	}
	if strings.ToLower(format) != "table" && format != "" {
		return Render(w, format, t, rep)
	}

	fmt.Fprintf(w, "%s history %s → %s (per %s, times in %s)\n\n", rep.Project,
		rep.From.Local().Format("2006-01-02 15:04"), rep.To.Local().Format("2006-01-02 15:04"), rep.By, rep.TimeZone)
	if err := Render(w, "table", t, nil); err != nil {
		return err
	}
	if len(rep.Events) > 0 {
		fmt.Fprintln(w, "\nEVENTS:")
		for _, e := range rep.Events {
			fmt.Fprintf(w, "  %s  %s\n", e.At.Local().Format("2006-01-02 15:04"), e.Text)
		}
	}
	if len(rep.StorageBoxes) > 0 {
		fmt.Fprintln(w, "\nSTORAGE:")
		for _, b := range rep.StorageBoxes {
			line := fmt.Sprintf("  %s: %s → %s", b.Name, humanBytes(b.FirstUsed), humanBytes(b.LastUsed))
			if b.Capacity > 0 {
				line += fmt.Sprintf(" of %s (%.0f%%)", humanBytes(b.Capacity), b.LastUsed/b.Capacity*100)
			}
			fmt.Fprintln(w, line)
		}
	}
	fmt.Fprintln(w)
	if len(rep.Flags) == 0 {
		fmt.Fprintln(w, "FLAGS: no flags")
	} else {
		fmt.Fprintln(w, "FLAGS:")
		for _, f := range rep.Flags {
			fmt.Fprintf(w, "  %s: %s\n", f.Resource, f.Reason)
		}
	}
	fmt.Fprintln(w, noRAMNote)
	return nil
}

func bucketColumn(by string) string {
	if by == "hour" {
		return "hour"
	}
	return "day"
}
