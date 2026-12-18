package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/syncer"
	"github.com/spf13/cobra"
)

// syncRow is one project's sync result in -o json / csv.
type syncRow struct {
	syncer.Result
	RateRemaining int    `json:"rate_remaining"`
	Error         string `json:"error,omitempty"`
}

func newSyncCmd(env *Env) *cobra.Command {
	var verbose bool
	var keep string
	cmd := &cobra.Command{
		Use:   "sync [project...]",
		Short: "Copy metrics from Hetzner into the local history database",
		Long: `Copies server metrics (cpu, disk, network at 60 s resolution), traffic
counters and storage box usage into the local database, starting where the
previous sync stopped (or 30 days back, Hetzner's limit, on the first run).

Hetzner deletes a server's metrics together with the server, so only synced
data survives a server rotation. Run sync regularly ("schedule install" does
it every 15 minutes) and once more right before a rotation.

Without arguments all registered projects are synced. A project that fails
does not stop the others; the exit code is 1 if any failed. Samples older
than --keep are deleted afterwards.

Output: nothing by default (it runs from launchd), one line per project with
-v, or a result per project with -o json / -o csv.`,
		Example: `  hcloud-metrics sync
  hcloud-metrics sync myapp-staging -v
  hcloud-metrics sync --keep 180d
  hcloud-metrics sync -o json | jq '.projects[] | {project, samples}'`,
		ValidArgsFunction: completeProjects(env),
		RunE: func(cmd *cobra.Command, args []string) error {
			keepFor, err := parseSpan(keep)
			if err != nil {
				return fmt.Errorf("--keep: %w", err)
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

			tableOut := strings.ToLower(env.Format) == "table" || env.Format == ""
			verbose = verbose && tableOut // keep json and csv parseable
			failed := 0
			var rows []syncRow
			for _, p := range projects {
				c, err := clientFor(env, p)
				if err != nil {
					fmt.Fprintf(env.Err, "ERROR %s: %v\n", p, err)
					rows = append(rows, syncRow{Result: syncer.Result{Project: p}, Error: err.Error()})
					failed++
					continue
				}
				ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Minute)
				res, err := syncer.Sync(ctx, p, c, st, env.Now())
				cancel()
				for _, w := range res.Warnings {
					fmt.Fprintf(env.Err, "WARN %s: %s\n", p, w)
				}
				row := syncRow{Result: res, RateRemaining: c.Rate.Remaining}
				row.Project = p
				if err != nil {
					fmt.Fprintf(env.Err, "ERROR %s: %v\n", p, err)
					row.Error = err.Error()
					rows = append(rows, row)
					failed++
					continue
				}
				rows = append(rows, row)
				if verbose {
					fmt.Fprintf(env.Out, "%s: %d servers, %d new samples, %d API requests left this hour\n",
						p, res.Servers, res.Samples, c.Rate.Remaining)
				}
			}
			pruned, err := st.Prune(env.Now().Add(-keepFor))
			if err != nil {
				return err
			}
			if verbose && pruned > 0 {
				fmt.Fprintf(env.Out, "pruned %d rows older than %s\n", pruned, keep)
			}
			if !tableOut {
				t := Table{Columns: []string{"project", "servers", "new_samples", "rate_remaining", "error"}}
				for _, r := range rows {
					t.Rows = append(t.Rows, []string{r.Project, strconv.Itoa(r.Servers), strconv.Itoa(r.Samples), strconv.Itoa(r.RateRemaining), r.Error})
				}
				if rows == nil {
					rows = []syncRow{}
				}
				if err := Render(env.Out, env.Format, t, map[string]any{"projects": rows, "pruned_rows": pruned}); err != nil {
					return err
				}
			}
			if failed > 0 {
				return fmt.Errorf("%d of %d projects failed", failed, len(projects))
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "print a summary line per project")
	cmd.Flags().StringVar(&keep, "keep", "400d", "delete stored samples older than this (e.g. 400d, 90d)")
	return cmd
}
