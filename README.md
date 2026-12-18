# hcloud-metrics

`hcloud-metrics` is a read-only metrics CLI for Hetzner Cloud projects such as
myapp-staging, myapp-production, shop-staging and shop-production.
It has three uses:

- **Ops check:** what the servers are doing right now (`status`).
- **Review:** the last 30 days or longer, per day or per hour (`sync` + `history`).
- **Deploys and server rotations:** a live view of servers, floating IPs and
  volumes moving (`watch`).

It only ever sends `GET` requests. Use read-only API tokens.

## Install

```bash
make install    # go install + links the Claude Code skill into ~/.claude/skills/
```

Requires Go 1.27+ and macOS (Keychain, launchd).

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
| `status [project…]` | Shows the current state from Hetzner: servers (CPU, disk, network over the last 10 min, traffic), volumes, floating IPs, storage boxes, flags. |
| `sync [project…]` | Copies metrics (60 s steps), traffic and storage usage into the local database, from where the last run stopped. |
| `history <project>` | Shows per-day or per-hour avg/p95/max from the local database, plus rotation events, storage trend and flags. |
| `watch <project>` | Live view that refreshes every 15 s, with an event log of servers appearing, relabeled or deleted and the floating IP and volume moving. |
| `schedule install\|uninstall\|status` | Manages the launchd agent that runs `sync` every 15 min. |

All commands take `-o table|json|csv` and `--home`. `--help` on any command
explains it with examples.

## Why `sync` matters

Hetzner keeps server metrics for 30 days, and deletes them together with the
server. Myapp's blue/green rotation replaces the server, so without a local
copy the history would end at every rotation. `sync` stores everything in
`~/Library/Application Support/hcloud-metrics/metrics.db` (SQLite; kept for
400 days, see `sync --keep`).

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
| Scheduled sync log | `<home>/sync.log` |

`<home>` defaults to `~/Library/Application Support/hcloud-metrics`. Set
`--home` or `$HCLOUD_METRICS_HOME` to change it.

## Development

```bash
make test    # go test -race ./...
make lint    # gofmt + go vet
make build
```

Design: `docs/superpowers/specs/2026-12-18-hcloud-metrics-design.md`.
