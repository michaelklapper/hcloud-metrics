# hcloud-metrics

Read-only CLI for Hetzner Cloud metrics (status, history, watch). See
README.md for usage and `docs/superpowers/specs/` for the design.

## Rules

- **Before any pull request**, run the `pre-pr-checks` skill (`make check`).
  No PR without a passing run on the pushed commit.
- Go code follows `.claude/rules/effective-go.md` (Effective Go).
- Read only: only `GET` requests reach Hetzner. Tokens live in the Keychain
  and never appear in code, tests, logs, commits or output.
- This repository is public. Commits use the GitHub no-reply address
  (`git config user.email`); no personal email, names of private systems,
  hostnames or IPs other than documentation ranges (203.0.113.0/24).
- Tests first; `go test -race ./...` must pass.

## Commands

```bash
brew bundle      # dev tools from Brewfile
make test        # go test -race ./...
make check       # everything a PR must pass
make install     # binary into $(go env GOPATH)/bin + Claude Code skill
```
