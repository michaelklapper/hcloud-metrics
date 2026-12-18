---
name: hcloud-metrics
description: Checks Hetzner Cloud metrics for the myapp and shop projects with the hcloud-metrics CLI. Covers the current status during operations, a review of the last 30 days, and a live watch during deploys or server rotations, and finds CPU, disk, network, traffic and storage bottlenecks. Use when asked about server load, performance, bottlenecks, metrics, capacity, or to watch a deploy or rotation.
---

# hcloud-metrics

`hcloud-metrics` is a read-only CLI for Hetzner Cloud projects. It never
changes anything at Hetzner. `hcloud-metrics --help` and `<command> --help`
explain every command in detail.

If `hcloud-metrics` is not found, call it as `~/go/bin/hcloud-metrics`. If
that is missing too, it is not installed: the owner runs `make install` in
the hcloud-metrics repo.

## Projects

One Hetzner project per environment, named `<app>-<env>`:
`myapp-staging`, `myapp-production`, `shop-staging`,
`shop-production`. Not all may exist yet. Start with:

```bash
hcloud-metrics auth list
```

`missing` or `rejected` means the owner has to store a token (see Rules).

## Recipes

**Ops check (what is happening now):**

```bash
hcloud-metrics status <project> -o json
```

Report per server: CPU avg/max, disk and network throughput, traffic share;
volumes and floating IP targets; storage box fill level; every flag.

**30-day review:**

```bash
hcloud-metrics sync <project>
hcloud-metrics history <project> --since 30d -o json
```

Always sync first. Summarize per day, then name:
- the busiest days
- flagged days, with the reason for each flag
- rotations (the `events`: one server deleted, a new one first seen)
- how storage box usage moved

Compare load before and after each rotation. For a closer look at one day,
use `--since 2d --by hour`.

**During a deploy or server rotation:**
- The owner can watch in their own terminal: `! hcloud-metrics watch <project>`.
  It redraws until Ctrl-C, so do not start it without `--ticks`.
- Claude can watch in bounded slices:
  `hcloud-metrics watch <project> --ticks 8 --interval 15s` (about 2 minutes).
  Repeat between deploy steps.
- Read the EVENTS in order. A healthy myapp rotation looks like this:
  1. A new server appears with `app=myapp-pending`.
  2. The volume moves to it.
  3. The floating IP moves to it.
  4. Its label becomes `app=myapp`.
  5. The old server is deleted.
  
  If the floating IP or the volume stays on the old server, or the old server
  is gone while the new one is not `running`, say so at once.
- After the rotation, run `hcloud-metrics sync <project>` so the old server's
  metrics are kept.

## Reading the numbers

- **CPU** is a percentage of the whole server across all cores. 100% means
  every core is busy.
- **Flags:**
  - CPU p95 ≥ 80%.
  - Outgoing traffic ≥ 80% of the included traffic.
  - Storage box ≥ 80% full.
  - In `history` only: a day or hour whose disk or network p95 is more than
    3× the median of the whole range (a relative spike).
- **Disk and network have no absolute limit.** Hetzner publishes none per
  server type. Compare them with the project's own normal levels.
- **Hetzner has no RAM metric.** If the app is slow but CPU, disk and network
  look normal, say that memory is unmeasured here. Suggest checking it on the
  server (e.g. `free -m`, container memory) instead of calling the server
  healthy.
- **Traffic** counters reset with the billing period and start at zero on a
  new server.
- **Gaps in history:** the scheduled sync only runs while the Mac is awake.
  A server deleted while it slept loses its unsynced metrics.
  `hcloud-metrics schedule status` shows whether the schedule runs.

## Rules

- Read only. Never suggest the Hetzner Console, `hcloud` or Tofu commands as
  part of a metrics check. Infrastructure changes go through the infra repo's
  own process.
- **Never ask for, print or paste an API token.** To add a project, ask the
  owner to run `! hcloud-metrics auth set <project>` themselves, with a
  read-only token from the Hetzner Console (project → Security → API tokens).
- Exit code 1 means at least one project failed. Read stderr: it names the
  project and the fix.
- A rate-limit message means wait. Do not loop on retries.
