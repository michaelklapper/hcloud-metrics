package cli

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/analyze"
	"github.com/michaelklapper/hcloud-metrics/internal/selector"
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
	Bucket     string    `json:"bucket"`
	Start      time.Time `json:"start"`
	Server     string    `json:"server"`
	ServerID   int64     `json:"server_id"`
	Active     string    `json:"active,omitempty"` // yes, part or no: a floating IP pointed here; omitted if not recorded
	VCPUs      int       `json:"vcpus"`            // at the end of the bucket
	vcpusStart int
	CPU        *statsJSON           `json:"cpu,omitempty"`
	Series     map[string]statsJSON `json:"series,omitempty"`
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
	hasActive    bool
}

func newHistoryCmd(env *Env) *cobra.Command {
	var since, by, server, series, selFlag string
	cmd := &cobra.Command{
		Use:   "history [project]",
		Short: "Summarize stored metrics per day or hour, across server rotations",
		Long: `Summarizes the local history (filled by "sync") per day or per hour. It does
not call Hetzner, so it also covers servers that were deleted in a rotation
and periods older than Hetzner's 30 days. Run "sync <project>" first for
up-to-date numbers. The project can be left out when only one is registered.

Each row is one server in one day/hour:
  ACTIVE         whether a floating IP pointed at the server (yes, part of the
                 bucket, - = no, ? = not recorded); with blue/green that is the
                 server receiving the traffic. Shown once sync has recorded
                 floating IPs.
  VCPUS          the server's vCPUs (2→4 when it was resized in that bucket)
  CPU            avg / p95 / max, percent of the whole server (all vCPUs at
                 the time; the Hetzner console shows it multiplied by them)
  DISK_R/W       p95 of disk read/write throughput
  IOPS_R/W       p95 of read/write operations per second
  NET_IN/OUT     p95 of public network throughput

Days and hours are in your Mac's time zone, named in the header (e.g. CET).
In -o json every timestamp is UTC ("…Z"); "bucket" is the local day/hour label
and "time_zone" names the zone.

-l app=myapp selects servers by label. History matches every label value a
server carried while sync saw it, so app=myapp also finds the old server
that was relabelled myapp-retired before the rotation deleted it, and the
new one that started as myapp-pending: the role is followed across
rotations even though the server names carry timestamps.

EVENTS shows when servers were created (Hetzner's creation time), the window
in which they were deleted (between the last sync that saw them and the next
one), floating IPs moving between servers, and resizes — that is where a
rotation happened. STORAGE shows how storage box usage moved.

FLAGS:
  cpu      a bucket's CPU p95 ≥ 80 %
  spike    a bucket's disk or network p95 is more than 3× the median p95
           of the whole range (Hetzner publishes no absolute disk/network
           limits per server type, so this is relative)
Hetzner has no RAM metric.`,
		Example: `  hcloud-metrics history myapp-staging
  hcloud-metrics history myapp-production --since 7d --by hour
  hcloud-metrics history myapp-staging -l app=myapp --series cpu
  hcloud-metrics history myapp-staging --by hour --since 2d -l app=myapp
  hcloud-metrics history myapp-staging -o json`,
		Args:              cobra.MaximumNArgs(1),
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
			sel, err := parseSelector(selFlag)
			if err != nil {
				return err
			}
			groups := map[string]bool{}
			for _, g := range strings.Split(series, ",") {
				g = strings.TrimSpace(g)
				if g != "cpu" && g != "disk" && g != "network" {
					return fmt.Errorf("--series: unknown %q (use cpu, disk, network)", g)
				}
				groups[g] = true
			}
			project, err := oneProject("history", args, env.registry())
			if err != nil {
				return err
			}
			st, err := env.openStore()
			if err != nil {
				return err
			}
			defer st.Close()

			to := env.Now().UTC()
			rep, err := buildHistory(st, project, to.Add(-span), to, size, by, server, sel, groups)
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
	addSelectorFlag(cmd, &selFlag)
	cmd.Flags().StringVar(&server, "server", "", "only servers with this exact name (rotated servers get new names: prefer -l)")
	cmd.Flags().StringVar(&series, "series", "cpu,disk,network", "which metric groups to show")
	return cmd
}

func buildHistory(st *store.Store, project string, from, to time.Time, size time.Duration, by, serverName string, sel selector.Selector, groups map[string]bool) (historyReport, error) {
	rep := historyReport{Project: project, TimeZone: zoneLabel(to), From: from.UTC(), To: to.UTC(), By: by, Rows: []historyRow{}, Events: []historyEvent{}, Flags: []analyze.Flag{}, StorageBoxes: []boxTrend{}}
	label := func(t time.Time) string {
		if size >= 24*time.Hour {
			return t.Format("2006-01-02")
		}
		return t.Format("2006-01-02 15:00")
	}
	bucketEnd := func(start time.Time) time.Time {
		if size >= 24*time.Hour {
			return start.In(time.Local).AddDate(0, 0, 1)
		}
		return start.Add(size)
	}
	servers, err := st.Servers(project, from, to)
	if err != nil {
		return rep, err
	}
	names := map[int64]string{}
	for _, s := range servers {
		names[s.ID] = fmt.Sprintf("%s (%d)", s.Name, s.ID)
	}
	fips, err := floatingIPHistory(st, project, from, to, names)
	if err != nil {
		return rep, err
	}
	rep.Events = append(rep.Events, fips.events...)
	rep.hasActive = len(fips.times) > 0

	for _, s := range servers {
		if serverName != "" && s.Name != serverName || !sel.MatchesEver(s.LabelsSeen) {
			continue
		}
		name := names[s.ID]
		for i := 1; i < len(s.Specs); i++ {
			if sp := s.Specs[i]; !sp.Since.Before(from) && !sp.Since.After(to) {
				rep.Events = append(rep.Events, historyEvent{At: sp.Since, Text: fmt.Sprintf("%s resized from %s to %s",
					name, specText(s.Specs[i-1]), specText(sp))})
			}
		}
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
			for _, b := range analyze.BucketBy(analyze.NormalizeCPUWith(smp, s.CoresAt), size, time.Local) {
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
		for start, r := range rows {
			end := bucketEnd(start)
			r.vcpusStart, r.VCPUs = s.CoresAt(start), s.CoresAt(end.Add(-time.Second))
			r.Active = fips.active(s.ID, start, end)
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
	cols := []string{bucketColumn(rep.By), "server"}
	if rep.hasActive {
		cols = append(cols, "active")
	}
	cols = append(cols, "vcpus", "cpu_avg", "cpu_p95", "cpu_max", "disk_r_p95", "disk_w_p95", "iops_r/w_p95", "net_in_p95", "net_out_p95")
	t := Table{Columns: cols}
	for _, r := range rep.Rows {
		cpu := []string{"-", "-", "-"}
		if r.CPU != nil {
			cpu = []string{pct(r.CPU.Avg), pct(r.CPU.P95), pct(r.CPU.Max)}
		}
		row := []string{r.Bucket, fmt.Sprintf("%s (%d)", r.Server, r.ServerID)}
		if rep.hasActive {
			row = append(row, map[string]string{"yes": "yes", "part": "part", "no": "-", "": "?"}[r.Active])
		}
		vcpus := strconv.Itoa(r.VCPUs)
		if r.vcpusStart != r.VCPUs {
			vcpus = strconv.Itoa(r.vcpusStart) + "→" + vcpus
		}
		row = append(append(row, vcpus), cpu...)
		row = append(row,
			p95(r, "disk_read_bytes_per_s", humanRate), p95(r, "disk_write_bytes_per_s", humanRate),
			p95(r, "disk_read_iops", num)+"/"+p95(r, "disk_write_iops", num),
			p95(r, "net_in_bytes_per_s", humanRate), p95(r, "net_out_bytes_per_s", humanRate))
		t.Rows = append(t.Rows, row)
	}
	if strings.ToLower(format) != "table" && format != "" {
		return Render(w, format, t, rep)
	}

	fmt.Fprintf(w, "%s history %s → %s · per %s · times in %s\n\n", rep.Project,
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

// specText describes a server type, e.g. "cx22 (2 vCPU)".
func specText(sp store.Spec) string {
	if sp.Type == "" {
		return fmt.Sprintf("%d vCPU", sp.Cores)
	}
	return fmt.Sprintf("%s (%d vCPU)", sp.Type, sp.Cores)
}

// fipHistory is what the floating IP snapshots of a range say.
type fipHistory struct {
	times   []time.Time              // snapshot times, oldest first
	targets map[int64]map[int64]bool // unix time → servers a floating IP pointed at
	events  []historyEvent
}

// floatingIPHistory reads the floating IP snapshots sync took and turns
// changes of target into events.
func floatingIPHistory(st *store.Store, project string, from, to time.Time, names map[int64]string) (fipHistory, error) {
	h := fipHistory{targets: map[int64]map[int64]bool{}}
	snaps, err := st.Snapshots(project, "floating_ip", from, to)
	if err != nil {
		return h, err
	}
	target := func(v float64) string {
		if v == 0 {
			return "unassigned"
		}
		if n, ok := names[int64(v)]; ok {
			return n
		}
		return fmt.Sprintf("server %d", int64(v))
	}
	type last struct {
		value float64
		at    time.Time
	}
	prev := map[string]last{}
	for _, sn := range snaps {
		ts := sn.TS.Unix()
		if h.targets[ts] == nil {
			h.targets[ts] = map[int64]bool{}
			h.times = append(h.times, sn.TS)
		}
		if sn.Value != 0 {
			h.targets[ts][int64(sn.Value)] = true
		}
		if p, ok := prev[sn.Resource]; ok && p.value != sn.Value {
			h.events = append(h.events, historyEvent{At: sn.TS, Text: fmt.Sprintf("floating IP %s moved from %s to %s between %s and %s",
				sn.Resource, target(p.value), target(sn.Value), p.at.Local().Format("2006-01-02 15:04"), sn.TS.Local().Format("2006-01-02 15:04"))})
		}
		prev[sn.Resource] = last{sn.Value, sn.TS}
	}
	return h, nil
}

// active says whether a floating IP pointed at server during [start, end):
// yes (at every snapshot), part, no, or "" when no snapshot falls in it.
func (h fipHistory) active(server int64, start, end time.Time) string {
	n, hits := 0, 0
	for _, t := range h.times {
		if t.Before(start) || !t.Before(end) {
			continue
		}
		n++
		if h.targets[t.Unix()][server] {
			hits++
		}
	}
	switch {
	case n == 0:
		return ""
	case hits == n:
		return "yes"
	case hits == 0:
		return "no"
	}
	return "part"
}

func bucketColumn(by string) string {
	if by == "hour" {
		return "hour"
	}
	return "day"
}
