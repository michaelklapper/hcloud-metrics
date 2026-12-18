package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/michaelklapper/hcloud-metrics/internal/schedule"
	"github.com/spf13/cobra"
)

func init() { extraCommands = append(extraCommands, newScheduleCmd) }

// Seams for tests.
var (
	launchctl = func(ctx context.Context, args ...string) ([]byte, error) {
		// #nosec G204 -- fixed binary; arguments are subcommands and our own plist path, never shell-parsed
		return exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
	}
	executable = func() (string, error) {
		p, err := os.Executable()
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(p)
	}
	launchAgentsDir = func() (string, error) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "LaunchAgents"), nil
	}
)

func launchdDomain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

func plistPath() (string, error) {
	dir, err := launchAgentsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, schedule.Label+".plist"), nil
}

func newScheduleCmd(env *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "schedule",
		Short: "Run sync every 15 minutes in the background (macOS launchd)",
		Long: `Installs a launchd agent for your user that runs "hcloud-metrics sync" every
15 minutes and at login, so history keeps growing and survives server
rotations without you thinking about it. While the Mac sleeps nothing runs;
the next sync backfills the gap from Hetzner (up to 30 days back).

The agent runs the installed binary (make install / go install), reads
tokens from the Keychain like any other run, and logs one line per project
and run to sync.log in the data directory (rotated to sync.log.1 at 1 MB,
about a month of runs). It carries no token.`,
		Example: `  hcloud-metrics schedule install
  hcloud-metrics schedule status
  hcloud-metrics schedule uninstall`,
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "install",
			Short: "Install (or reinstall) the launchd agent and start it",
			Long: `Writes ~/Library/LaunchAgents/` + schedule.Label + `.plist and loads it.
The agent runs this binary (a Homebrew install is referenced through
/opt/homebrew/bin, so brew upgrade keeps it working). Run it again after
moving the binary or changing --home.`,
			Example: `  hcloud-metrics schedule install
  hcloud-metrics schedule install --home ~/hcloud-metrics-data`,
			Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				bin, err := executable()
				if err != nil {
					return err
				}
				bin = schedule.StableBinary(bin)
				if err := schedule.CheckBinary(bin); err != nil {
					return err
				}
				b, err := schedule.Plist(bin, env.Home, schedule.DefaultInterval)
				if err != nil {
					return err
				}
				path, err := plistPath()
				if err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
					return err
				}
				// unload a previous version; failing means it was not loaded
				_, _ = launchctl(cmd.Context(), "bootout", launchdDomain()+"/"+schedule.Label)
				if err := os.WriteFile(path, b, 0o600); err != nil {
					return err
				}
				if out, err := launchctl(cmd.Context(), "bootstrap", launchdDomain(), path); err != nil {
					return fmt.Errorf("launchctl bootstrap: %w: %s", err, strings.TrimSpace(string(out)))
				}
				fmt.Fprintf(env.Out, "installed %s\nruns %s sync every %s; log: %s\n",
					path, bin, schedule.DefaultInterval, schedule.LogPath(env.Home))
				return nil
			},
		},
		&cobra.Command{
			Use:     "uninstall",
			Short:   "Stop and remove the launchd agent (history stays)",
			Long:    `Unloads and deletes the launchd agent. The history database and the tokens stay.`,
			Example: `  hcloud-metrics schedule uninstall`,
			Args:    cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				path, err := plistPath()
				if err != nil {
					return err
				}
				_, _ = launchctl(cmd.Context(), "bootout", launchdDomain()+"/"+schedule.Label)
				if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
				fmt.Fprintln(env.Out, "removed the scheduled sync")
				return nil
			},
		},
		&cobra.Command{
			Use:   "status",
			Short: "Show whether the agent is loaded and the end of its log",
			Long: `Shows whether launchd has the agent loaded, its state and last exit code,
and the last lines of sync.log, so you can see when the last sync ran.`,
			Example: `  hcloud-metrics schedule status`,
			Args:    cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				out, err := launchctl(cmd.Context(), "print", launchdDomain()+"/"+schedule.Label)
				if err != nil {
					fmt.Fprintln(env.Out, "loaded: no (run: hcloud-metrics schedule install)")
				} else {
					fmt.Fprintln(env.Out, "loaded: yes")
					sc := bufio.NewScanner(strings.NewReader(string(out)))
					for sc.Scan() {
						l := strings.TrimSpace(sc.Text())
						if strings.HasPrefix(l, "state =") || strings.HasPrefix(l, "last exit code =") || strings.HasPrefix(l, "runs =") {
							fmt.Fprintln(env.Out, "  "+l)
						}
					}
				}
				if size, ok := dbSize(env.dbPath()); ok {
					fmt.Fprintf(env.Out, "database: %s (details: hcloud-metrics db)\n", humanBytes(float64(size)))
				}
				log := schedule.LogPath(env.Home)
				b, err := os.ReadFile(filepath.Clean(log))
				if errors.Is(err, fs.ErrNotExist) {
					fmt.Fprintf(env.Out, "log %s: none yet\n", log)
					return nil
				}
				if err != nil {
					return fmt.Errorf("read %s: %w", log, err)
				}
				lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
				fmt.Fprintf(env.Out, "last lines of %s:\n", log)
				for _, l := range lines[max(0, len(lines)-5):] {
					fmt.Fprintln(env.Out, "  "+l)
				}
				return nil
			},
		},
	)
	return cmd
}
