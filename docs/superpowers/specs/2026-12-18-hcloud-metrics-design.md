# hcloud-metrics — design

Date: 2026-12-18 · Status: implemented (v0.1.5, 2026-12-19). Approved in
conversation on 2026-12-18; this file was updated afterwards to match the code.

## Intent

A Go CLI that reads metrics from the owner's Hetzner Cloud projects so they can
(a) check the current state during operations, (b) review the past 30 days, and
(c) watch live while a deploy or server rotation runs. Nothing is slow today; the
tool exists so a bottleneck can be found quickly when one appears. A Claude Code
skill wraps it so Claude can run the checks and read the results.

Projects: several apps, one Hetzner project per app and environment
(e.g. `myapp-staging`, `myapp-production`).

## Goals

- Credentials only in the macOS Keychain (`zalando/go-keyring`), CLI built with cobra.
- Descriptive `--help` on every command, with examples.
- History that **survives server rotations**: a blue/green rotation
  deletes the old server,
  and Hetzner's metrics go with it. Hetzner also keeps metrics for 30 days only.
- Live view during a rotation that follows servers by label, not ID.
- Output as table (default), JSON or CSV.

## Non-goals

- No writes to Hetzner. The tool only reads; tokens should be read-only.
- No alerting, dashboards or always-on collector on a server (no Hetzner token
  on any server).
- No RAM metric: Hetzner's metrics API has none (cpu, disk, network only). The
  skill says so, so nobody reads "no flag" as "memory is fine".

## Anti-goals

- A token in a file, env var, shell history or log.
- A command that can change infrastructure.
- Flags that cry wolf: thresholds stay few and explainable.

## Approaches

1. **Query Hetzner only** — no local state. Rejected: history would reset with
   every rotation and stop at 30 days.
2. **Local recorder on the Mac (chosen)** — `sync` stores samples in SQLite;
   launchd runs it every 15 minutes; each run backfills from the last stored
   sample (up to Hetzner's 30 days), so Mac sleep loses nothing unless a server
   is deleted while the Mac is off.
3. **Collector on a server** — continuous, but needs a Hetzner token on a
   server. Rejected (infra rules, anti-goal).

## Design

### Facts from the Hetzner API (OpenAPI spec, 2026-12-18)

- Cloud API `https://api.hetzner.cloud/v1`; Storage Boxes `https://api.hetzner.com/v1`.
  One token per project; both APIs accept it for that project's resources.
- `GET /servers/{id}/metrics?type=cpu,disk,network&start&end&step`; series
  `cpu` (percent per vCPU — 100 = one full vCPU; divide by `server_type.cores`),
  `disk.0.iops.read|write` (iop/s), `disk.0.bandwidth.read|write` (bytes/s),
  `network.0.pps.in|out`, `network.0.bandwidth.in|out` (bytes/s).
  Values are `[unix_ts, "string"]`. 30-day retention; ≤500 samples per request.
- `GET /servers` has `label_selector`, `included_traffic`, `ingoing_traffic`,
  `outgoing_traffic`, `server_type.cores`, `labels`.
- `GET /storage_boxes`: `stats.size|size_data|size_snapshots` (bytes),
  `storage_box_type.size` (capacity bytes), `labels`.
- Rate limit per token per hour; headers `RateLimit-Limit`, `RateLimit-Remaining`,
  `RateLimit-Reset`; 429 when exhausted.

### Commands (binary `hcloud-metrics`)

| Command | Does |
|---|---|
| `auth set <project>` | Prompts for the token without echo (or reads stdin), checks it with one API call, stores it in the Keychain (service `hcloud-metrics`, account = project), registers the project. |
| `auth list` | Projects and whether each token works (and its rate-limit headroom). |
| `auth remove <project>` | Deletes the Keychain entry and the registration. |
| `status [project…] [--window 10m] [-l selector]` | Now: per server CPU (normalized), disk, network over the window (default last 10 min, 1m–30d; avg/max), which server is active, traffic used vs included; volumes; floating IPs and their target; storage boxes used vs capacity. Flags. All projects if none given. |
| `history [project] [--since 30d] [--by day\|hour] [-l selector] [--server name] [--series cpu,disk,network]` | From the local store: per bucket avg/p95/max of each series, server names as they were, which server was active; rotations and resizes listed as events; storage trend. Flags per bucket. `-l` follows a role across rotations. |
| `watch [project] [--interval 15s] [-l selector] [--ticks n]` | Redraws a table each tick, counting down to the next one: servers (with labels/status), latest metrics, which server holds the floating IP and the volume, rate-limit remaining; event log of servers appearing, relabeled, deleted, IP/volume moving. When the rate budget runs low it waits until Hetzner refills it. Ctrl-C (or `--ticks`) ends. |
| `sync [project…] [--keep 120d]` | Records samples into the store, from the last stored sample per server (or 30 days back) up to now, in ≤500-sample chunks at 60 s step; also records servers, storage box and traffic snapshots; prunes samples older than `--keep`. Quiet unless `-v`; non-zero exit on failure. `--log-file` (used by the schedule) time-stamps lines and rotates at 1 MB. |
| `schedule install\|uninstall\|status` | Writes/removes a launchd agent that runs `sync` every 15 min, logs to `<home>/sync.log`. |
| `db` | Size of the history database, growth per day and the size to expect at `--keep 120d`, per project. |
| `skill install\|uninstall\|show [--dir]` | Writes the skill built into the binary to `~/.claude/skills/hcloud-metrics/SKILL.md` (or `--dir`). |

`history` and `watch` take no project argument when only one project is
registered. A selector (`-l app=myapp`, also `key!=value`, `key`, `!key`)
picks servers by label, the way Hetzner's `label_selector` does.

Global flags: `-o`/`--format table|json|csv` (`watch`: table, or json with one
object per tick), `--home` (data/config dir; default
`~/Library/Application Support/hcloud-metrics`, env `HCLOUD_METRICS_HOME`),
`--version`.

### Flags (bottleneck signals)

- CPU (normalized) p95 ≥ 80 % in a bucket / avg ≥ 80 % over the last 10 min.
- Traffic used ≥ 80 % of included.
- Storage box used ≥ 80 % of capacity.
- Disk and network: no absolute limit is published per server type, so they are
  shown, not flagged; `history` marks a bucket whose p95 exceeds 3× the median
  p95 of the whole range.

### Storage

SQLite (`modernc.org/sqlite`, pure Go) at `<home>/metrics.db`. Tables: servers
(project, id, name, labels, every label value seen, cores, first/last seen,
deleted_at), server_specs (server type over time, for resizes), series
(id, project, server_id, name: each metric series of a server once) and points
(series_id, ts, value — PK on (series_id, ts) so backfill is idempotent; about
25 bytes per sample, schema version 3), snapshots (project, kind, resource, metric, ts, value) for traffic
and storage boxes. Raw 60 s samples kept 120 days by default (`sync --keep`), then pruned.
`<home>/projects.json` lists registered projects (names only, no secrets).

### Skill

`skill/hcloud-metrics/SKILL.md` in this repo, embedded in the binary and
written to `~/.claude/skills/` by `hcloud-metrics skill install` (`make install`
runs it), so the skill always matches the installed version and works from
every app repository. Tells Claude:
which command for an ops check, a 30-day review, a rotation; run `sync` before
`history`; how to read flags; CPU is normalized; no RAM metric; never print or
ask for tokens in chat (the owner runs `auth set` in a separate terminal window — Claude Code's `!` prefix has no terminal to prompt in); read only.

## Left to the builder

Package layout, table rendering, exact help wording, test doubles (go-keyring's
`MockInit`, `httptest` servers for both APIs).
