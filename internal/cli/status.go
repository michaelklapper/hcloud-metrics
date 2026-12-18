package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
	"github.com/michaelklapper/hcloud-metrics/internal/selector"
	"github.com/spf13/cobra"
)

func init() { extraCommands = append(extraCommands, newStatusCmd) }

const noRAMNote = "note: Hetzner reports no RAM metric — if the app is slow but CPU, disk and network look fine, check memory on the server"

func newStatusCmd(env *Env) *cobra.Command {
	var windowFlag, selFlag string
	cmd := &cobra.Command{
		Use:   "status [project...]",
		Short: "Show the current state: servers, volumes, floating IPs, storage boxes, flags",
		Long: `Reads the current state straight from Hetzner (not from the local history):

  servers        CPU (percent of the whole server, all vCPUs: 100 % = every
                 core busy; the Hetzner console instead adds the cores up,
                 so 90 % here on 2 vCPUs is 180 % there), disk throughput
                 and IOPS, network throughput — average and maximum over the
                 last --window — plus outgoing traffic against the included
                 traffic of the billing period. "-" means Hetzner returned
                 no samples for the window (e.g. a server created seconds ago).
                 Windows up to ~80 min use 10 s samples; longer ones use
                 coarser samples so each server costs one API request.
                 Hetzner computes short windows (up to ~30 min) from rates
                 over a few seconds, so maxima are spikier here than in
                 history, which always asks for long ranges.
  ACTIVE         the floating IP(s) pointing at the server: with blue/green that
                 is the server receiving the traffic ("-" = none)
  volumes        size and which server they are attached to
  floating ips   which server they point at
  storage boxes  used space against capacity

FLAGS lists bottleneck signals: CPU p95 ≥ 80 %, traffic ≥ 80 % of included,
storage box ≥ 80 % full. Hetzner has no RAM metric.

Without arguments all registered projects are shown. A project that fails
is reported on stderr and the others are still shown; exit code 1 then.
-o csv prints the server table only.`,
		Example: `  hcloud-metrics status
  hcloud-metrics status myapp-staging
  hcloud-metrics status myapp-production --window 30m
  hcloud-metrics status myapp-staging -l app=myapp      # only the serving role
  hcloud-metrics status -o json | jq '.projects[].flags'`,
		ValidArgsFunction: completeProjects(env),
		RunE: func(cmd *cobra.Command, args []string) error {
			window, err := parseWindow(windowFlag)
			if err != nil {
				return err
			}
			sel, err := parseSelector(selFlag)
			if err != nil {
				return err
			}
			projects, err := projectsOrAll(args, env.registry())
			if err != nil {
				return err
			}
			now := env.Now().UTC()
			var results []projectStatus
			failed := 0
			for _, p := range projects {
				c, err := clientFor(env, p)
				if err != nil {
					fmt.Fprintf(env.Err, "ERROR %s: %v\n", p, err)
					failed++
					continue
				}
				ctx, cancel := context.WithTimeout(cmd.Context(), 60*time.Second)
				ps, err := collectLive(ctx, c, p, now, window, sel)
				cancel()
				if err != nil {
					fmt.Fprintf(env.Err, "ERROR %s: %v\n", p, describeErr(p, err))
					failed++
					continue
				}
				for _, w := range ps.Warnings {
					fmt.Fprintf(env.Err, "WARN %s: %s\n", p, w)
				}
				results = append(results, ps)
			}
			if err := renderStatus(env.Out, env.Format, now, window, results); err != nil {
				return err
			}
			if failed > 0 {
				return fmt.Errorf("%d of %d projects failed", failed, len(projects))
			}
			return nil
		},
	}
	addSelectorFlag(cmd, &selFlag)
	cmd.Flags().StringVar(&windowFlag, "window", "10m", "metrics window for averages and maxima, 1m to 30d (e.g. 10m, 2h, 7d)")
	return cmd
}

// addSelectorFlag adds -l/--selector, shared by status, watch and history.
func addSelectorFlag(cmd *cobra.Command, into *string) {
	cmd.Flags().StringVarP(into, "selector", "l", "", "only servers with these labels, e.g. app=myapp or app=myapp,env=staging (also key!=value, key, !key)")
}

func parseSelector(s string) (selector.Selector, error) {
	sel, err := selector.Parse(s)
	if err != nil {
		return sel, fmt.Errorf("--selector: %w", err)
	}
	return sel, nil
}

// parseWindow reads --window: at least a minute (a few samples), at most
// Hetzner's 30-day retention.
func parseWindow(s string) (time.Duration, error) {
	w, err := parseSpan(s)
	if err == nil && (w < time.Minute || w > hetzner.Retention) {
		err = fmt.Errorf("%s is outside 1m to 30d (Hetzner keeps 30 days of metrics)", s)
	}
	if err != nil {
		return 0, fmt.Errorf("--window: %w", err)
	}
	return w, nil
}

func renderStatus(w io.Writer, format string, now time.Time, window time.Duration, results []projectStatus) error {
	switch strings.ToLower(format) {
	case "json":
		if results == nil {
			results = []projectStatus{}
		}
		return Render(w, format, Table{}, map[string]any{
			"collected_at": now.Format(time.RFC3339), "window": window.String(), "projects": results})
	case "csv":
		return Render(w, format, serverTable(results), nil)
	case "table", "":
	default:
		return Render(w, format, Table{}, nil) // reports the unknown format
	}

	fmt.Fprintf(w, "status at %s (metrics: last %s)\n\n", now.Local().Format("2006-01-02 15:04:05 MST"), window)
	hasServers := false
	for _, p := range results {
		if len(p.Servers) == 0 {
			fmt.Fprintf(w, "%s: no servers\n", p.Name)
		} else {
			hasServers = true
		}
	}
	if hasServers {
		if err := Render(w, "table", serverTable(results), nil); err != nil {
			return err
		}
		fmt.Fprintln(w, cpuNote)
	}

	vt := Table{Columns: []string{"project", "volume", "size", "attached_to"}}
	ft := Table{Columns: []string{"project", "floating_ip", "name", "points_to"}}
	bt := Table{Columns: []string{"project", "storage_box", "used", "capacity", "used_%"}}
	var flags []string
	for _, p := range results {
		for _, v := range p.Volumes {
			vt.Rows = append(vt.Rows, []string{p.Name, v.Name, strconv.Itoa(v.SizeGB) + " GB", v.Server})
		}
		for _, f := range p.FloatingIPs {
			ft.Rows = append(ft.Rows, []string{p.Name, f.IP, f.Name, f.Server})
		}
		for _, b := range p.StorageBoxes {
			bt.Rows = append(bt.Rows, []string{p.Name, b.Name, humanBytes(float64(b.UsedBytes)), humanBytes(float64(b.CapacityBytes)), fmt.Sprintf("%.0f%%", b.UsedPct)})
		}
		for _, f := range p.Flags {
			flags = append(flags, fmt.Sprintf("  %s / %s: %s", p.Name, f.Resource, f.Reason))
		}
	}
	for _, sec := range []Table{vt, ft, bt} {
		if len(sec.Rows) > 0 {
			fmt.Fprintln(w)
			if err := Render(w, "table", sec, nil); err != nil {
				return err
			}
		}
	}
	fmt.Fprintln(w)
	if len(flags) == 0 {
		fmt.Fprintln(w, "FLAGS: no flags")
	} else {
		fmt.Fprintln(w, "FLAGS:")
		fmt.Fprintln(w, strings.Join(flags, "\n"))
	}
	fmt.Fprintln(w, noRAMNote)
	return nil
}
