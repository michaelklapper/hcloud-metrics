package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/michaelklapper/hcloud-metrics/skill"
	"github.com/spf13/cobra"
)

const skillName = "hcloud-metrics"

func defaultSkillDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "skills")
}

func newSkillCmd(env *Env) *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:   "skill",
		Short: "Install the Claude Code skill that matches this binary",
		Long: `The hcloud-metrics skill teaches Claude Code how to use this tool: the ops
check, the 30-day review, watching a rotation, and the rules (read only,
never handle tokens). The skill text is built into the binary, so
"skill install" always installs the version that matches it. Run it again
after upgrading (brew upgrade hcloud-metrics).`,
		Example: `  hcloud-metrics skill install
  hcloud-metrics skill install --dir ./.claude/skills   # for one repository only
  hcloud-metrics skill show | less
  hcloud-metrics skill uninstall`,
	}
	cmd.PersistentFlags().StringVar(&dir, "dir", defaultSkillDir(), "skills directory")
	cmd.AddCommand(
		&cobra.Command{
			Use:   "install",
			Short: "Write the skill to <dir>/hcloud-metrics/SKILL.md (default ~/.claude/skills)",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				target := filepath.Join(dir, skillName)
				if fi, err := os.Lstat(target); err == nil && fi.Mode()&os.ModeSymlink != 0 {
					// an older "make install" linked a checkout here: replace
					// the link, never write through it
					if err := os.Remove(target); err != nil {
						return err
					}
				}
				if err := os.MkdirAll(target, 0o755); err != nil {
					return err
				}
				path := filepath.Join(target, "SKILL.md")
				if err := os.WriteFile(path, skill.Markdown, 0o644); err != nil {
					return err
				}
				fmt.Fprintf(env.Out, "installed %s (version %s); Claude Code picks it up in new sessions\n", path, Version)
				return nil
			},
		},
		&cobra.Command{
			Use:   "uninstall",
			Short: "Remove the installed skill",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				target := filepath.Join(dir, skillName)
				fi, err := os.Lstat(target)
				switch {
				case errors.Is(err, fs.ErrNotExist):
					fmt.Fprintln(env.Out, "no skill installed at", target)
					return nil
				case err != nil:
					return err
				case fi.Mode()&os.ModeSymlink != 0:
					err = os.Remove(target)
				default:
					if err = os.Remove(filepath.Join(target, "SKILL.md")); err == nil || errors.Is(err, fs.ErrNotExist) {
						err = os.Remove(target) // fails if other files were added: those stay
					}
				}
				if err != nil {
					return fmt.Errorf("remove %s: %w", target, err)
				}
				fmt.Fprintln(env.Out, "removed", target)
				return nil
			},
		},
		&cobra.Command{
			Use:   "show",
			Short: "Print the skill text",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				_, err := env.Out.Write(skill.Markdown)
				return err
			},
		},
	)
	return cmd
}
