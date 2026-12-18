// Package cli wires the hcloud-metrics commands.
package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/creds"
	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
	"github.com/michaelklapper/hcloud-metrics/internal/store"
	"github.com/spf13/cobra"
)

// Env carries everything commands touch outside the process, so tests can
// replace it.
type Env struct {
	Home      string
	Format    string
	Out, Err  io.Writer
	In        io.Reader
	Now       func() time.Time
	NewClient func(token string) *hetzner.Client
	Sleep     func(context.Context, time.Duration)
}

func (e *Env) registry() creds.Registry {
	return creds.Registry{Path: filepath.Join(e.Home, "projects.json")}
}

func (e *Env) openStore() (*store.Store, error) {
	return store.Open(e.dbPath())
}

// Version is set by main from the build (-ldflags "-X main.version=…").
var Version = "dev"

// Execute runs the CLI and returns the process exit code.
func Execute() int {
	env := &Env{
		Out: os.Stdout, Err: os.Stderr, In: os.Stdin,
		Now:       time.Now,
		NewClient: hetzner.New,
		Sleep:     sleepCtx,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	cmd := newRootCmd(env)
	if err := cmd.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	return 0
}

// sleepCtx waits for d or until ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

const rootLong = `hcloud-metrics reads metrics from your Hetzner Cloud projects. It only reads:
it never creates, changes or deletes anything at Hetzner.

Use it to
  - check the current state during operations         (status)
  - review the last 30 days or longer                   (sync, history)
  - watch a deploy or a server rotation as it happens   (watch)

Each Hetzner project (e.g. myapp-staging, myapp-production,
shop-staging) has its own API token. Tokens live only in the macOS
Keychain (service "hcloud-metrics", account = project name). Create a
read-only token in the Hetzner Console under Security → API tokens.

Hetzner keeps server metrics for 30 days and deletes them with the server.
"sync" copies them into a local SQLite database, so history survives server
rotations and grows past 30 days. Data lives in
  ~/Library/Application Support/hcloud-metrics   (or --home, $HCLOUD_METRICS_HOME)

First run:
  hcloud-metrics auth set myapp-staging     # paste the read-only token
  hcloud-metrics sync                          # backfill up to 30 days
  hcloud-metrics schedule install              # sync every 15 minutes
  hcloud-metrics skill install                 # the Claude Code skill

Hetzner reports no memory metric: if CPU, disk and network look fine but the
app is slow, look at memory on the server itself.`

func newRootCmd(env *Env) *cobra.Command {
	var homeFlag string
	root := &cobra.Command{
		Use:           "hcloud-metrics",
		Short:         "Read-only metrics for Hetzner Cloud projects: status, history, live watch",
		Long:          rootLong,
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			home, err := creds.Home(homeFlag)
			if err != nil {
				return err
			}
			env.Home = home
			return nil
		},
	}
	root.PersistentFlags().StringVar(&homeFlag, "home", "", "data directory (default: $HCLOUD_METRICS_HOME or ~/Library/Application Support/hcloud-metrics)")
	root.PersistentFlags().StringVarP(&env.Format, "format", "o", "table", "output format: table, json or csv")
	root.AddCommand(newAuthCmd(env), newSyncCmd(env), newSkillCmd(env))
	for _, extra := range extraCommands {
		root.AddCommand(extra(env))
	}
	return root
}

// extraCommands lets later files register commands without touching root.go.
var extraCommands []func(*Env) *cobra.Command

// clientFor returns a client authenticated for project.
func clientFor(env *Env, project string) (*hetzner.Client, error) {
	tok, err := creds.Token(project)
	if err != nil {
		return nil, err
	}
	return env.NewClient(tok), nil
}

// projectsOrAll returns args checked against the registry, or every
// registered project when args is empty.
func projectsOrAll(args []string, reg creds.Registry) ([]string, error) {
	known, err := reg.List()
	if err != nil {
		return nil, err
	}
	if len(known) == 0 {
		return nil, fmt.Errorf("no projects registered; run: hcloud-metrics auth set <project>")
	}
	if len(args) == 0 {
		return known, nil
	}
	for _, a := range args {
		if !slices.Contains(known, a) {
			return nil, fmt.Errorf("unknown project %s; registered: %s (add one with: hcloud-metrics auth set <project>)", creds.Display(a), strings.Join(known, ", "))
		}
	}
	return args, nil
}

// oneProject returns the project named in args, or the only registered
// project when args is empty. With several registered it asks the user to
// pick one, naming them, because cmd works on a single project.
func oneProject(cmd string, args []string, reg creds.Registry) (string, error) {
	projects, err := projectsOrAll(args, reg)
	if err != nil {
		return "", err
	}
	if len(projects) > 1 {
		return "", fmt.Errorf("several projects registered; run: hcloud-metrics %s <project> (one of %s)", cmd, strings.Join(projects, ", "))
	}
	return projects[0], nil
}

// completeProjects offers registered project names for shell completion.
func completeProjects(env *Env) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
		home, err := creds.Home(cmd.Flag("home").Value.String())
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		list, _ := creds.Registry{Path: filepath.Join(home, "projects.json")}.List()
		return list, cobra.ShellCompDirectiveNoFileComp
	}
}

// describeErr turns API errors into advice the user can act on.
func describeErr(project string, err error) error {
	switch {
	case hetzner.IsUnauthorized(err):
		return fmt.Errorf("token rejected by Hetzner; run: hcloud-metrics auth set %s", project)
	case hetzner.IsRateLimited(err):
		return fmt.Errorf("rate limit reached at Hetzner; try again later: %w", err)
	}
	return err
}
