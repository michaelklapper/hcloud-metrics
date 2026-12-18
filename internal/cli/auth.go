package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/creds"
	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func newAuthCmd(env *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Manage the per-project Hetzner API tokens in the Keychain",
		Long: `Each Hetzner project has its own API token. hcloud-metrics keeps them in the
macOS Keychain (service "hcloud-metrics", account = project name) and the
project names in projects.json in the data directory. Tokens are never
written to files, printed, or passed as flags.

Use a read-only token: hcloud-metrics only reads. Create it in the Hetzner
Console → your project → Security → API tokens → "Read".`,
	}
	cmd.AddCommand(newAuthSetCmd(env), newAuthListCmd(env), newAuthRemoveCmd(env))
	return cmd
}

func newAuthSetCmd(env *Env) *cobra.Command {
	return &cobra.Command{
		Use:   "set <project>",
		Short: "Store (or replace) the API token for a project",
		Long: `Asks for the project's Hetzner API token without echoing it, checks it with
one read request, and stores it in the Keychain. If the token is rejected,
nothing is stored.

The project name is your own label for the Hetzner project; use
<app>-<environment>, e.g. myapp-staging. Without a terminal the token is
read from the first line of standard input.`,
		Example: `  hcloud-metrics auth set myapp-staging
  hcloud-metrics auth set shop-production
  # from a password manager, without a prompt:
  op read op://ops/hetzner-myapp-staging/token | hcloud-metrics auth set myapp-staging`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			project := args[0]
			if err := creds.ValidProjectName(project); err != nil {
				return err
			}
			token, err := readToken(env, project)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 20*time.Second)
			defer cancel()
			if err := env.NewClient(token).Ping(ctx); err != nil {
				if hetzner.IsUnauthorized(err) {
					return fmt.Errorf("token rejected by Hetzner, nothing stored")
				}
				return fmt.Errorf("could not check the token, nothing stored: %w", err)
			}
			if err := creds.SetToken(project, token); err != nil {
				return err
			}
			if err := env.registry().Add(project); err != nil {
				return err
			}
			fmt.Fprintf(env.Out, "stored token for %s in the Keychain\n", project)
			return nil
		},
	}
}

func readToken(env *Env, project string) (string, error) {
	var token string
	if f, ok := env.In.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprintf(env.Err, "Hetzner API token for %s (read-only recommended): ", project)
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(env.Err)
		if err != nil {
			return "", fmt.Errorf("read token: %w", err)
		}
		token = string(b)
	} else {
		line, err := bufio.NewReader(env.In).ReadString('\n')
		if err != nil && line == "" {
			return "", fmt.Errorf("no token on stdin; run this command yourself in a terminal window (not through Claude Code's ! prefix) so it can prompt for the token")
		}
		token = line
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", fmt.Errorf("empty token, nothing stored")
	}
	return token, nil
}

type authStatus struct {
	Project       string `json:"project"`
	Token         string `json:"token"`
	RateRemaining *int   `json:"rate_remaining,omitempty"`
	RateLimit     *int   `json:"rate_limit,omitempty"`
	Error         string `json:"error,omitempty"`
}

func newAuthListCmd(env *Env) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List projects and check that each token works",
		Long: `Lists the registered projects. For each, makes one read request and shows
whether the token works (ok), is not in the Keychain (missing), or was
refused by Hetzner (rejected), plus how many API requests are left this hour.`,
		Example: `  hcloud-metrics auth list
  hcloud-metrics auth list -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			projects, err := env.registry().List()
			if err != nil {
				return err
			}
			var rows []authStatus
			tbl := Table{Columns: []string{"project", "token", "rate_remaining"}}
			for _, p := range projects {
				st := authStatus{Project: p}
				c, err := clientFor(env, p)
				switch {
				case errors.Is(err, creds.ErrNoToken):
					st.Token = "missing"
				case err != nil:
					st.Token, st.Error = "error", err.Error()
				default:
					ctx, cancel := context.WithTimeout(cmd.Context(), 20*time.Second)
					perr := c.Ping(ctx)
					cancel()
					switch {
					case perr == nil:
						st.Token = "ok"
						rem, lim := c.Rate.Remaining, c.Rate.Limit
						st.RateRemaining, st.RateLimit = &rem, &lim
					case hetzner.IsUnauthorized(perr):
						st.Token = "rejected"
					default:
						st.Token, st.Error = "error", perr.Error()
					}
				}
				rate := "-"
				if st.RateRemaining != nil {
					rate = strconv.Itoa(*st.RateRemaining) + "/" + strconv.Itoa(*st.RateLimit)
				}
				rows = append(rows, st)
				tbl.Rows = append(tbl.Rows, []string{p, st.Token, rate})
			}
			if len(projects) == 0 {
				fmt.Fprintln(env.Err, "no projects registered; run: hcloud-metrics auth set <project>")
			}
			return Render(env.Out, env.Format, tbl, map[string]any{"projects": rows})
		},
	}
}

func newAuthRemoveCmd(env *Env) *cobra.Command {
	return &cobra.Command{
		Use:               "remove <project>",
		Short:             "Delete a project's token from the Keychain and unregister it",
		Long:              `Deletes the project's token from the Keychain and removes it from the project list. Stored history stays in the database.`,
		Example:           `  hcloud-metrics auth remove shop-staging`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeProjects(env),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := creds.DeleteToken(args[0]); err != nil {
				return err
			}
			if err := env.registry().Remove(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(env.Out, "removed %s\n", args[0])
			return nil
		},
	}
}
