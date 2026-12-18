# hcloud-metrics

`hcloud-metrics` is a read-only metrics CLI for Hetzner Cloud projects, one
project per app and environment (e.g. myapp-staging, myapp-production).
It has three uses:

- **Ops check:** what the servers are doing right now (`status`).
- **Review:** the last 30 days or longer, per day or per hour (`sync` + `history`).
- **Deploys and server rotations:** a live view of servers, floating IPs and
  volumes moving (`watch`).

## Made for AI coding agents

`hcloud-metrics` is meant to be run by an AI coding agent such as
[Claude Code](https://claude.com/claude-code) as well as by you. The binary
carries an [Agent Skill](https://agentskills.io) that tells the agent when to
use which command and how to read the numbers. `hcloud-metrics skill install`
writes it to `~/.claude/skills/hcloud-metrics/SKILL.md`. Then you can ask
"why is staging slow?" or "watch the production rotation" and the agent runs
`status`, `history` or `watch` itself. `-o json` gives it machine-readable
output.

That is why the tool is read-only. An agent runs commands on its own, so this
one can only look:

- It only ever sends `GET` requests; nothing at Hetzner can change.
- Use read-only API tokens as a second safeguard.
- Tokens stay in the Keychain and never appear in output, so they never reach
  the agent's context.

Changes to your infrastructure stay with you and the tools you already use
for them.

## Install

With Homebrew (this repository is its own tap):

```bash
brew tap michaelklapper/hcloud-metrics https://github.com/michaelklapper/hcloud-metrics
brew trust --formula michaelklapper/hcloud-metrics/hcloud-metrics   # Homebrew asks this for third-party taps
brew install hcloud-metrics
hcloud-metrics skill install       # the Claude Code skill, matching this version
```

Upgrade with `brew update && brew upgrade hcloud-metrics`, then run
`hcloud-metrics skill install` again. `brew install --HEAD hcloud-metrics`
builds the latest commit on `main` instead of the latest release.

From a checkout: `make install` (go install, then `skill install`).

Requires macOS (Keychain, launchd); building needs Go 1.27+.

## First run

```bash
hcloud-metrics auth set myapp-staging   # paste a read-only token; stored in the Keychain
hcloud-metrics sync -v                     # backfills up to 30 days
hcloud-metrics schedule install            # sync every 15 minutes from now on
hcloud-metrics status
```

Create the token in the Hetzner Console: project → Security → API tokens →
permission **Read**. Every Hetzner project needs its own token.

## Commands

| Command | What it does |
|---|---|
| `auth set\|list\|remove` | Manages per-project tokens in the Keychain (service `hcloud-metrics`). |
| `status [project…]` | Shows the current state from Hetzner: servers (which one is active, CPU, disk, network over the last 10 min, traffic), volumes, floating IPs, storage boxes, flags. |
| `sync [project…]` | Copies metrics (60 s steps), traffic and storage usage into the local database, from where the last run stopped. |
| `history [project]` | Shows per-day or per-hour avg/p95/max from the local database, which server was active, plus rotation and resize events, storage trend and flags. The project can be left out when only one is registered. |
| `watch [project]` | Live view that refreshes every 15 s, with an event log of servers appearing, relabeled or deleted and the floating IP and volume moving. The project can be left out when only one is registered. |
| `schedule install\|uninstall\|status` | Manages the launchd agent that runs `sync` every 15 min. |
| `db` | Shows the history database's size, growth per day and the size to expect at `--keep 120d`, per project. |
| `skill install\|uninstall\|show` | Installs the Claude Code skill built into the binary. |

`status`, `watch` and `history` take `-l app=myapp` to select servers by
label; in `history` it follows the role across rotations. All commands take
`--home`, and `-o table|json|csv` (`watch`: table or json, one JSON object per
refresh). `--help` on any command explains it with examples.

## Reading the numbers

- **CPU** is a share of all vCPUs: 100% means every core is busy. The Hetzner
  console adds the cores up instead, so 90% here on 2 vCPUs is 180% there.
  JSON carries both (`cpu`, `cpu_hetzner`). History divides by the vCPUs a
  server had at the time, so a resize does not distort earlier days.
- **Active** is the server a floating IP points at: in a blue/green setup,
  the one receiving the traffic.
- **Times:** tables use your Mac's time zone and name it (e.g. CET); JSON
  timestamps are always UTC.
- **`-`** means Hetzner returned no samples (e.g. a server created seconds
  ago), not an idle server.

## Why `sync` matters

Hetzner keeps server metrics for 30 days, and deletes them together with the
server. A blue/green rotation replaces the server, so without a local
copy the history would end at every rotation. `sync` stores everything in
`~/Library/Application Support/hcloud-metrics/metrics.db` (SQLite; kept for
120 days by default; `sync --keep 365d` keeps more). One server adds about 13,000 samples a day;
`hcloud-metrics db` shows the current size, how fast it grows and where it
levels off, and `schedule status` shows the size too.

## Limits

- **No RAM metric.** Hetzner's metrics API only has CPU, disk and network.
- **Disk and network are flagged only by spikes** relative to their own
  median. Hetzner publishes no per-type limits for them.
- **Gaps while the Mac sleeps are backfilled** on the next sync, unless the
  server was deleted in the meantime.

## Data and secrets

| What | Where |
|---|---|
| API tokens | macOS Keychain only (service `hcloud-metrics`, account = project) |
| Project list | `<home>/projects.json` (names only) |
| History | `<home>/metrics.db` |
| Scheduled sync log | `<home>/sync.log`, rotated to `sync.log.1` at 1 MB (about a month each) |
| launchd's own output | `<home>/launchd.log` (only if the binary cannot start) |

`<home>` defaults to `~/Library/Application Support/hcloud-metrics`. Set
`--home` or `$HCLOUD_METRICS_HOME` to change it.

## Development

```bash
brew bundle   # dev tools: golangci-lint, staticcheck, gosec, govulncheck, gitleaks
make test     # go test -race ./...
make check    # everything a pull request must pass
make build
```

`make check` runs gofmt and go vet, staticcheck, gosec, govulncheck,
golangci-lint (`.golangci.yml`), `go test -race`, gitleaks over the whole
history, and a check that every commit uses a GitHub no-reply email. In
Claude Code the `pre-pr-checks` skill runs it before each pull request; Go
code follows `.claude/rules/effective-go.md`.

Design: `docs/superpowers/specs/2026-12-18-hcloud-metrics-design.md`.
