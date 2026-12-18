package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func init() { extraCommands = append(extraCommands, newDBCmd) }

// defaultKeepDays is sync's default --keep, in days: four months covers a
// season of load patterns while the database stays small.
const defaultKeepDays = 120

// growthWindow is how far back db looks to measure growth.
const growthWindow = 7 * 24 * time.Hour

func (e *Env) dbPath() string { return filepath.Join(e.Home, "metrics.db") }

// dbSize is the size of the database with its write-ahead log; ok is false
// when there is no database yet.
func dbSize(path string) (size int64, ok bool) {
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		fi, err := os.Stat(p)
		if err != nil {
			if p == path {
				return 0, false
			}
			continue
		}
		size += fi.Size()
	}
	return size, true
}

type dbReport struct {
	Path          string         `json:"path"`
	SizeBytes     int64          `json:"size_bytes"`
	BytesPerDay   float64        `json:"growth_bytes_per_day"`
	ExpectedBytes float64        `json:"expected_bytes_at_default_keep"`
	Projects      []dbProjectRow `json:"projects"`
}

type dbProjectRow struct {
	Project   string    `json:"project"`
	Servers   int       `json:"servers"`
	Samples   int       `json:"samples"`
	Snapshots int       `json:"snapshots"`
	Oldest    time.Time `json:"oldest"`
	Newest    time.Time `json:"newest"`
}

func newDBCmd(env *Env) *cobra.Command {
	return &cobra.Command{
		Use:   "db",
		Short: "Show how large the local history database is and how fast it grows",
		Long: fmt.Sprintf(`Shows where the history database is, its size on disk (with SQLite's
write-ahead log), how much it grew per day over the last 7 days (or since
the first sample, if that is more recent), and what
size to expect once it holds sync's default %d days (--keep). From then on
it stays about that size: sync deletes older samples and SQLite reuses the
space. Per project: servers, samples, snapshots and the time range covered.

Rough guide: one server adds about 13,000 samples a day (9 series at one
per minute). Reads only the local database, never Hetzner.`, defaultKeepDays),
		Example: `  hcloud-metrics db
  hcloud-metrics db -o json | jq .size_bytes`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path := env.dbPath()
			if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
				fmt.Fprintf(env.Out, "no data yet at %s; run: hcloud-metrics sync\n", path)
				return nil
			}
			st, err := env.openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			now := env.Now().UTC()
			usage, err := st.Usage(now.Add(-growthWindow))
			if err != nil {
				return err
			}
			size, _ := dbSize(path)
			rep := dbReport{Path: path, SizeBytes: size, Projects: []dbProjectRow{}}
			total, recent := 0, 0
			span := growthWindow // shorter while the database is younger than that
			for _, u := range usage {
				total += u.Samples
				recent += u.RecentSamples
				if age := now.Sub(u.Oldest); u.Samples > 0 && age < span {
					span = max(age, time.Hour)
				}
				rep.Projects = append(rep.Projects, dbProjectRow{Project: u.Project, Servers: u.Servers,
					Samples: u.Samples, Snapshots: u.Snapshots, Oldest: u.Oldest, Newest: u.Newest})
			}
			if total > 0 {
				perSample := float64(size) / float64(total)
				rep.BytesPerDay = float64(recent) / span.Hours() * 24 * perSample
				rep.ExpectedBytes = rep.BytesPerDay * defaultKeepDays
			}

			t := Table{Columns: []string{"project", "servers", "samples", "snapshots", "oldest", "newest"}}
			for _, p := range rep.Projects {
				t.Rows = append(t.Rows, []string{p.Project, strconv.Itoa(p.Servers), strconv.Itoa(p.Samples),
					strconv.Itoa(p.Snapshots), localDay(p.Oldest), localDay(p.Newest)})
			}
			if f := strings.ToLower(env.Format); f != "table" && f != "" {
				return Render(env.Out, env.Format, t, rep)
			}
			fmt.Fprintf(env.Out, "database  %s\n", rep.Path)
			fmt.Fprintf(env.Out, "size      %s (with the write-ahead log)\n", humanBytes(float64(rep.SizeBytes)))
			if rep.BytesPerDay > 0 {
				fmt.Fprintf(env.Out, "growth    about %s per day (measured over %s); with sync's default --keep %dd\n"+
					"          it levels off around %s (older samples are deleted, the space reused)\n",
					humanBytes(rep.BytesPerDay), spanText(span), defaultKeepDays, humanBytes(rep.ExpectedBytes))
			} else {
				fmt.Fprintln(env.Out, "growth    none in the last 7 days")
			}
			fmt.Fprintln(env.Out)
			return Render(env.Out, "table", t, nil)
		},
	}
}

func spanText(d time.Duration) string {
	if d >= 48*time.Hour {
		return fmt.Sprintf("the last %d days", int(d.Hours()/24))
	}
	return fmt.Sprintf("the last %d hours", int(d.Hours()))
}

func localDay(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02")
}
