---
name: hcloud-metrics
description: Checks Hetzner Cloud metrics with the hcloud-metrics CLI. Covers the current status during operations, a review of the last 30 days, and a live watch during deploys or server rotations, and finds CPU, disk, network, traffic and storage bottlenecks. Use when asked about server load, performance, bottlenecks, metrics, capacity, or to watch a deploy or rotation.
---

# hcloud-metrics

`hcloud-metrics` is a read-only CLI for Hetzner Cloud projects. It never
changes anything at Hetzner. `hcloud-metrics --help` and `<command> --help`
explain every command in detail.

If `hcloud-metrics` is not found, try `/opt/homebrew/bin/hcloud-metrics`
(Homebrew) and `~/go/bin/hcloud-metrics` (make install). If both are missing
it is not installed: see the README of github.com/michaelklapper/hcloud-metrics.
After an upgrade, `hcloud-metrics skill install` refreshes this skill.

## Projects

One Hetzner project per app and environment, named `<app>-<env>` (e.g.
`myapp-staging`, `myapp-production`).

**Read `PROJECTS.md` next to this file if it exists.** It holds the owner's
own projects, labels and rotation procedure; it is private, not part of the
public repository, and `skill install` never overwrites it. Where it differs
from the generic rotation below, it wins. Start with:

```bash
hcloud-metrics auth list
```

`missing` or `rejected` means the owner has to store a token (see Rules).

## Recipes

**Ops check (what is happening now):**

```bash
hcloud-metrics status <project> -o json
```

Report per server: which one is active (`floating_ips` not empty: it receives
the traffic), CPU avg/max, disk and network throughput, traffic share; volumes
and floating IP targets; storage box fill level; every flag. `-l app=myapp`
limits it to the serving role. A `-` instead of a number means Hetzner sent
no samples for the window (e.g. a server created seconds ago), not idle.

**30-day review:**

```bash
hcloud-metrics sync <project>
hcloud-metrics history <project> --since 30d -o json
```

Always sync first. Summarize per day, then name:
- the busiest days
- flagged days, with the reason for each flag
- rotations (the `events`: a server created, the floating IP moving to it,
  the old one deleted) and resizes
- how storage box usage moved

Compare load before and after each rotation. `-l app=myapp` follows the
serving role across rotations (it matches every label a server ever carried),
and the `active` field marks which server held the floating IP in each
bucket. For a closer look at one day, use `--since 2d --by hour`.
In JSON every timestamp is UTC; `bucket` and the table use the Mac's time
zone, named in `time_zone`. Give times to the owner in that zone.

**During a deploy or server rotation:**
- The owner can watch in a separate terminal window:
  `hcloud-metrics watch <project>`. It redraws until Ctrl-C. Do not suggest
  the `!` prefix for it, and never start it yourself without `--ticks`.
- Claude watches in bounded slices of about 90 seconds:
  `hcloud-metrics watch <project> --ticks 6 --interval 15s -o json`. Each line
  is one refresh with the new `events`. Give the Bash call a timeout of
  180000 ms. Repeat the call between deploy steps.
- Read the EVENTS in order. A typical blue/green rotation, with the role in
  the `app` label, looks like this (PROJECTS.md may describe the real one):
  1. A new server `myapp-<env>-<YYYYMMDD-HHMMSS>` appears with
     `app=myapp-pending`.
  2. The volume moves to it.
  3. The floating IP moves to it.
  4. Its label becomes `app=myapp`.
  5. The old server is relabeled `app=myapp-retired`.
  6. The old server is deleted.

  If the floating IP or the volume stays on the old server, if two servers
  carry `app=myapp`, or if the old server is gone while the new one is
  not `running`, say so at once.
- After the rotation, run `hcloud-metrics sync <project>` so the old server's
  metrics are kept.
- In `history`, a rotation shows as one server `created` and the old one
  `deleted between <time> and <time>`. The window is that wide because sync
  only notices a deletion on its next run.

## Reading the numbers

- **CPU** is a percentage of the whole server across all vCPUs: 100% means
  every core is busy. The Hetzner console adds the cores up instead (2 vCPUs
  go to 200%); `cpu_hetzner` in JSON is that scale. History divides by the
  vCPUs the server had at the time, so a resize does not distort old days.
- **Flags:**
  - CPU p95 ≥ 80%.
  - Outgoing traffic ≥ 80% of the included traffic.
  - Storage box ≥ 80% full.
  - In `history` only: a day or hour whose disk or network p95 is more than
    3× the median of the whole range (a relative spike).
- **Live vs history:** Hetzner computes samples of short ranges (up to about
  30 min: `status`, `watch`) from rates over a few seconds, and samples of
  long ranges (2 h and more: everything `sync` stores) smoother. Compare
  maxima only within one view; a live max above the history max is normal.
- **Disk and network have no absolute limit.** Hetzner publishes none per
  server type. Compare them with the project's own normal levels.
- **Hetzner has no RAM metric.** If the app is slow but CPU, disk and network
  look normal, say that memory is unmeasured here. Suggest checking it on the
  server (e.g. `free -m`, container memory) instead of calling the server
  healthy.
- **Traffic** counters reset with the billing period and start at zero on a
  new server.
- **Database size:** `hcloud-metrics db` shows the local history's size,
  growth per day and the expected size at the 120-day default limit. Mention it if
  asked about disk use or if it looks unexpectedly large.
- **Gaps in history:** the scheduled sync only runs while the Mac is awake.
  A server deleted while it slept loses its unsynced metrics.
  `hcloud-metrics schedule status` shows whether the schedule runs.

## Rules

- Read only. Never suggest the Hetzner Console, `hcloud` or Tofu commands as
  part of a metrics check. Infrastructure changes go through the infra repo's
  own process.
- **Never ask for, print or paste an API token.** To add a project, ask the
  owner to run `hcloud-metrics auth set <project>` themselves, in a separate
  terminal window, with a read-only token from the Hetzner Console
  (project → Security → API tokens).
  - The `!` prefix in Claude Code has no terminal to prompt in, so it
    cannot work.
  - Never suggest piping the token in through `!` or any command Claude
    runs: the token would land in the transcript.
- Exit code 1 means at least one project failed. Read stderr: it names the
  project and the fix.
- A rate-limit message means wait. Do not loop on retries.
