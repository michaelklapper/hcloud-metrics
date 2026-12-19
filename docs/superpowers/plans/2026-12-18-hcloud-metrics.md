# hcloud-metrics Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A read-only Go CLI (`hcloud-metrics`) with Keychain-stored per-project Hetzner tokens that shows current metrics, a rotation-proof local history, and a live watch view, plus a Claude Code skill that drives it.

**Architecture:** Thin HTTP client for the two Hetzner APIs → `sync` writes samples into a local SQLite store (idempotent, backfilling) → `status`/`history`/`watch` read from the API or the store and pass numbers through one `analyze` package that computes bucket stats and flags. Cobra CLI on top; launchd runs `sync` every 15 min.

**Tech Stack:** Go 1.27, `spf13/cobra` v1.10.2, `zalando/go-keyring` v0.2.8, `modernc.org/sqlite` v1.62.0, `golang.org/x/term`, stdlib `net/http`, `text/tabwriter`, `encoding/csv`.

**Spec:** `docs/superpowers/specs/2026-12-18-hcloud-metrics-design.md`

**Status:** done. Tasks 1–11 landed as the commits named in their last step;
Task 12 ran against a real staging project and `schedule` has been syncing
since 2026-12-18. Later changes (fixes after the live check, label selectors,
`db`, the skill embedded in the binary instead of symlinked, Homebrew formula)
are in the git history and the updated spec; this plan is kept as written.

## Global Constraints

- Module `github.com/michaelklapper/hcloud-metrics`; binary entry `cmd/hcloud-metrics`.
- Read only: the client only issues `GET`. No code path sends POST/PUT/DELETE to Hetzner.
- Tokens only in the Keychain: service `hcloud-metrics`, account = project name. Never in files, env, flags, logs or error messages.
- Cloud API base `https://api.hetzner.cloud/v1`; Storage Box API base `https://api.hetzner.com/v1` (both overridable for tests).
- Metrics: types `cpu,disk,network`; step 60 s; ≤500 samples per request; 30-day retention (never request older than now−30d).
- CPU stored raw; displayed normalized = raw / `server_type.cores`.
- Flags: CPU normalized ≥ 80 %; traffic used ≥ 80 % of included; storage box used ≥ 80 % of capacity; disk/network p95 > 3× median p95 of the range (history only).
- Home dir: `--home` > env `HCLOUD_METRICS_HOME` > `os.UserConfigDir()/hcloud-metrics`. Files: `metrics.db`, `projects.json`, `sync.log`.
- Help text in English; every command has `Long` and `Example`.
- Output `--format table|json|csv` on `status`, `history`, `auth list`; `watch` is table only.
- Timestamps stored and emitted as UTC RFC3339; table output shows local time.

## Review Focus

1. A project with zero servers (mid-rotation, or a project with only a storage box) → `status`/`watch` show "no servers", exit 0. Test in Task 7.
2. A server deleted between `GET /servers` and its metrics call (404) → warning on stderr, other servers continue, exit 0. Test in Task 5.
3. Token missing or revoked (no Keychain entry / HTTP 401) → error names the project and says `run: hcloud-metrics auth set <project>`, never echoes the token. Tests in Tasks 1 and 2.
4. HTTP 429 or `RateLimit-Remaining` < 50 → `sync` stops that project with a clear message, rows already written stay; `watch` doubles its interval until remaining recovers. Tests in Tasks 2, 5, 9.
5. First sync, or Mac off for > 30 days → backfill starts at now−30d and is split into ≤500-sample chunks; re-running sync inserts no duplicates. Tests in Tasks 3 and 5.

---

### Task 1: Scaffold, credentials and project registry

**Files:**
- Create: `go.mod`, `.gitignore` (`/hcloud-metrics`, `/dist`), `Makefile`, `cmd/hcloud-metrics/main.go` (calls `cli.Execute()`; stub in this task that prints version)
- Create: `internal/creds/creds.go`, `internal/creds/registry.go`
- Test: `internal/creds/creds_test.go`, `internal/creds/registry_test.go`

**Interfaces:**
- Produces:
  - `const Service = "hcloud-metrics"`
  - `var ErrNoToken = errors.New("no token")`
  - `func Token(project string) (string, error)` — wraps `ErrNoToken` with `fmt.Errorf("project %q has no token in the Keychain; run: hcloud-metrics auth set %s: %w", …)` on `keyring.ErrNotFound`
  - `func SetToken(project, token string) error`, `func DeleteToken(project string) error`
  - `func ValidProjectName(name string) error` — `^[a-z0-9][a-z0-9-]{0,62}$`
  - `type Registry struct{ Path string }`; `func (r Registry) List() ([]string, error)` (sorted, missing file = empty), `Add(name string) error` (idempotent), `Remove(name string) error`
  - `func Home(flag string) (string, error)` — precedence per Global Constraints; creates dir 0700

- [x] **Step 1: Write failing tests**
  - `TestTokenRoundTrip`: `keyring.MockInit()`; `SetToken("myapp-staging","t1")`; `Token` returns `"t1"`.
  - `TestTokenMissing`: `errors.Is(err, ErrNoToken)` and `err.Error()` contains `auth set myapp-staging` and not `t1`.
  - `TestValidProjectName`: ok `myapp-staging`, `shop-production`; error `""`, `Myapp`, `a b`, `../x`.
  - `TestRegistry`: Add b, a, a → List == `[a b]`; Remove a → `[b]`; file mode 0600; List on missing file → empty, nil.
  - `TestHomePrecedence`: flag beats env beats default; dir created with 0700.
- [x] **Step 2: Run** `go test ./internal/creds/...` → FAIL (undefined).
- [x] **Step 3: Implement** the functions above; registry is JSON `{"projects":[...]}` written via temp file + rename.
- [x] **Step 4: Run** `go test ./internal/creds/...` → PASS. `go vet ./...` clean.
- [x] **Step 5: Makefile** targets: `build` (`go build -o hcloud-metrics ./cmd/hcloud-metrics`), `test` (`go test -race ./...`), `lint` (`gofmt -l . ` empty + `go vet ./...`), `install` (filled in Task 11).
- [x] **Step 6: Commit** `feat: keychain credentials and project registry`.

### Task 2: Hetzner API client

**Files:**
- Create: `internal/hetzner/client.go`, `internal/hetzner/types.go`, `internal/hetzner/metrics.go`
- Test: `internal/hetzner/client_test.go`, `internal/hetzner/metrics_test.go` (use `httptest.NewServer`)

**Interfaces:**
- Produces:
  - `type Client struct{ CloudBase, BoxBase string; Token string; HTTP *http.Client; Rate RateLimit }` ; `func New(token string) *Client` (defaults bases, 15 s timeout)
  - `type RateLimit struct{ Limit, Remaining int; Reset time.Time }` — updated from headers on every response
  - `type APIError struct{ Status int; Code, Message, URL string }`; `func IsNotFound(err) bool`, `IsUnauthorized(err) bool`, `IsRateLimited(err) bool`
  - `type Server struct{ ID int64; Name, Status string; Labels map[string]string; Cores int; IncludedTraffic, IngoingTraffic, OutgoingTraffic int64; Created time.Time }` (Cores from `server_type.cores`; IncludedTraffic from `included_traffic`)
  - `type Volume struct{ ID int64; Name string; SizeGB int; ServerID *int64; Labels map[string]string }`
  - `type FloatingIP struct{ ID int64; Name, IP string; ServerID *int64; Labels map[string]string }`
  - `type StorageBox struct{ ID int64; Name, Status string; Labels map[string]string; CapacityBytes, UsedBytes, DataBytes, SnapshotBytes int64 }`
  - `type Sample struct{ TS time.Time; Value float64 }`; `type Series map[string][]Sample` (keys exactly as Hetzner: `cpu`, `disk.0.iops.read`, …)
  - `func (c *Client) Servers(ctx) ([]Server, error)`, `Volumes(ctx)`, `FloatingIPs(ctx)`, `StorageBoxes(ctx)` — follow `meta.pagination.next_page`, `per_page=50`
  - `func (c *Client) Metrics(ctx, serverID int64, start, end time.Time, step time.Duration) (Series, error)` — splits `[start,end)` into windows of `500*step`, merges, sorts by TS; clamps `start` to `now-30d`
  - `func (c *Client) Ping(ctx) error` — `GET /servers?per_page=1`
- Rule: error strings never contain the token; the `Authorization` header is set only on requests to `CloudBase`/`BoxBase` hosts.

- [x] **Step 1: Write failing tests**
  - `TestServersPaginates`: fake returns page 1 (`next_page:2`) and page 2; 3 servers total; `Cores` and labels parsed; request carries `Authorization: Bearer tok`; method is GET.
  - `TestStorageBoxesUsesBoxBase`: request hits BoxBase `/storage_boxes`; fields mapped (`stats.size`→UsedBytes, `storage_box_type.size`→CapacityBytes).
  - `TestMetricsChunks`: start..end = 1000 min at 60 s → fake sees 2 requests each with `step=60`, `type=cpu,disk,network`, windows ≤ 500×60 s; merged series sorted, values parsed from strings.
  - `TestMetricsClampsTo30Days`: start = now−40d → first request `start` ≥ now−30d−1m.
  - `TestRateLimitHeaders`: `RateLimit-Remaining: 42` → `c.Rate.Remaining == 42`.
  - `TestErrors`: 401 → `IsUnauthorized`; 404 → `IsNotFound`; 429 → `IsRateLimited`; none contain `tok`.
- [x] **Step 2: Run** `go test ./internal/hetzner/...` → FAIL.
- [x] **Step 3: Implement.** Parse Hetzner error body `{"error":{"code","message"}}` into `APIError`.
- [x] **Step 4: Run** → PASS.
- [x] **Step 5: Commit** `feat: read-only Hetzner Cloud and Storage Box client`.

### Task 3: SQLite store

**Files:**
- Create: `internal/store/store.go`, `internal/store/schema.sql` (`//go:embed`)
- Test: `internal/store/store_test.go` (temp dir DB)

**Interfaces:**
- Consumes: `hetzner.Server`, `hetzner.Sample`, `hetzner.Series`
- Produces:
  - `func Open(path string) (*Store, error)` — WAL, `busy_timeout=5000`, applies schema (`CREATE TABLE IF NOT EXISTS`), `PRAGMA user_version=1`
  - `func (s *Store) UpsertServers(project string, servers []hetzner.Server, seenAt time.Time) error` — sets `first_seen` once, `last_seen`, labels JSON, cores
  - `func (s *Store) MarkDeleted(project string, liveIDs []int64, at time.Time) error` — servers of the project not in liveIDs and `deleted_at IS NULL` get `deleted_at=at`
  - `func (s *Store) InsertSeries(project string, serverID int64, series hetzner.Series) (int, error)` — `INSERT OR IGNORE`, PK `(project, server_id, series, ts)`; returns rows inserted
  - `func (s *Store) LastSample(project string, serverID int64) (time.Time, bool, error)`
  - `func (s *Store) InsertSnapshot(project, kind, resource, metric string, ts time.Time, value float64) error` — kind `traffic|storage_box`
  - `type ServerRow struct{ ID int64; Name string; Labels map[string]string; Cores int; FirstSeen, LastSeen time.Time; DeletedAt *time.Time }`
  - `func (s *Store) Servers(project string, from, to time.Time) ([]ServerRow, error)` — servers alive at any point in range
  - `func (s *Store) Samples(project string, serverID int64, series string, from, to time.Time) ([]hetzner.Sample, error)`
  - `func (s *Store) Prune(before time.Time) (int64, error)`

- [x] **Step 1: Write failing tests**
  - `TestInsertSeriesIdempotent`: insert same 3 samples twice → second returns 0; `Samples` returns 3.
  - `TestLastSample`: none → `ok=false`; after insert → max TS.
  - `TestMarkDeleted`: servers 1,2 upserted; `MarkDeleted(live=[2])` → server 1 has DeletedAt, server 2 nil; `Servers(range)` still returns both.
  - `TestServersAcrossRotation`: server 1 seen d1–d3 deleted d3; server 2 first seen d3 → range d1–d5 returns both, range d4–d5 returns only 2.
  - `TestPrune`: samples older than cutoff removed, newer kept.
  - `TestConcurrentOpen`: two `Open` on same file, write from one while reading from other → no `SQLITE_BUSY` error.
- [x] **Step 2: Run** `go test ./internal/store/...` → FAIL.
- [x] **Step 3: Implement.** Store `ts` as INTEGER unix seconds.
- [x] **Step 4: Run** → PASS.
- [x] **Step 5: Commit** `feat: sqlite metrics store`.

### Task 4: Analysis — stats, buckets, flags

**Files:**
- Create: `internal/analyze/analyze.go`
- Test: `internal/analyze/analyze_test.go`

**Interfaces:**
- Consumes: `hetzner.Sample`
- Produces:
  - `type Stats struct{ Count int; Avg, P95, Max float64 }`; `func Compute(samples []hetzner.Sample) Stats` — P95 by nearest rank: sorted values, index `ceil(0.95*n)-1`
  - `func NormalizeCPU(samples []hetzner.Sample, cores int) []hetzner.Sample` — cores ≤ 0 treated as 1
  - `type Bucket struct{ Start time.Time; Stats Stats }`; `func BucketBy(samples []hetzner.Sample, size time.Duration, loc *time.Location) []Bucket` — day buckets start at local midnight
  - `type Flag struct{ Resource, Metric, Reason string }`
  - `const Threshold = 80.0`
  - `func CPUFlag(resource string, s Stats) *Flag` — P95 ≥ 80 (reason e.g. `cpu p95 86.2% ≥ 80%`)
  - `func RatioFlag(resource, metric string, used, total float64) *Flag` — used/total ≥ 0.8, nil if total ≤ 0
  - `func SpikeFlags(resource, metric string, buckets []Bucket) []Flag` — bucket P95 > 3× median of bucket P95s (median > 0)

- [x] **Step 1: Write failing tests**
  - `TestComputeP95`: values 1..100 → P95 = 95, Avg 50.5, Max 100; empty → Count 0.
  - `TestNormalizeCPU`: raw 200 on 4 cores → 50; cores 0 → unchanged.
  - `TestBucketByDayLocal`: samples 23:30 and 00:30 Europe/Berlin fall in two buckets.
  - `TestCPUFlag`: P95 80 → flag; 79.9 → nil.
  - `TestRatioFlag`: 80/100 → flag; 10/0 → nil.
  - `TestSpikeFlags`: P95s [10,10,10,40] → one flag on last bucket; all zero → none.
- [x] **Step 2: Run** → FAIL. **Step 3: Implement. Step 4: Run** → PASS.
- [x] **Step 5: Commit** `feat: stats, buckets and bottleneck flags`.

### Task 5: Sync

**Files:**
- Create: `internal/syncer/syncer.go`
- Test: `internal/syncer/syncer_test.go` (httptest fake + temp store)

**Interfaces:**
- Consumes: `hetzner.Client` methods, `store.Store` methods
- Produces:
  - `type Result struct{ Project string; Servers, Samples int; Warnings []string }`
  - `func Sync(ctx context.Context, project string, c *hetzner.Client, st *store.Store, now time.Time) (Result, error)`
- Order: `Servers` → `UpsertServers` → `MarkDeleted` → per server: from = `LastSample`+60 s or now−30d → `Metrics` → `InsertSeries`; then traffic snapshots (`traffic.ingoing_bytes`, `traffic.outgoing_bytes`, `traffic.included_bytes`) and storage boxes (`storage.used_bytes`, `storage.data_bytes`, `storage.snapshots_bytes`, `storage.capacity_bytes`).
- 404 on a server's metrics → warning `server <name> (<id>) disappeared during sync`, continue. 401 → return error. 429, or `Rate.Remaining < 50` before the next call → stop with error `rate limit low for <project> (remaining N, resets HH:MM)`; written rows stay.
- Storage box 403/404 (token may lack access) → warning, continue.

- [x] **Step 1: Write failing tests**
  - `TestSyncFirstRunBackfills30Days`: fake records requested windows; earliest start ≥ now−30d; samples stored.
  - `TestSyncResumesFromLastSample`: second run requests only from last TS+60 s.
  - `TestSyncServerGoneMidRun` (Review Focus 2): metrics 404 for one of two servers → Result has warning, other server's samples stored, err nil.
  - `TestSyncRateLimited` (Review Focus 4): fake returns `RateLimit-Remaining: 10` → error mentions `rate limit`; server rows already upserted remain.
  - `TestSyncMarksRotatedServerDeleted`: run 1 has server A; run 2 has only B → A DeletedAt set, A's samples still present.
- [x] **Step 2: Run** → FAIL. **Step 3: Implement. Step 4: Run** → PASS.
- [x] **Step 5: Commit** `feat: sync with backfill across rotations`.

### Task 6: CLI root, output, auth, sync command

**Files:**
- Create: `internal/cli/root.go`, `internal/cli/output.go`, `internal/cli/auth.go`, `internal/cli/sync.go`; update `cmd/hcloud-metrics/main.go`
- Test: `internal/cli/output_test.go`, `internal/cli/auth_test.go`

**Interfaces:**
- Consumes: `creds.*`, `hetzner.New`, `syncer.Sync`, `store.Open`
- Produces:
  - `func Execute() int`
  - `type Env struct{ Home string; Format string; Out, Err io.Writer; In io.Reader; Now func() time.Time; NewClient func(token string) *hetzner.Client }` — set up in root `PersistentPreRunE`; tests swap `NewClient` to point at httptest
  - `type Table struct{ Columns []string; Rows [][]string }`; `func Render(w io.Writer, format string, t Table, jsonValue any) error` — table via tabwriter, csv with header, json pretty-prints `jsonValue`; unknown format → error listing `table, json, csv`
  - `func clientFor(env *Env, project string) (*hetzner.Client, error)` — `creds.Token` + `env.NewClient`
  - `func projectsOrAll(args []string, reg creds.Registry) ([]string, error)` — unknown name → error listing registered projects
- Commands: `auth set <project>` (TTY → `term.ReadPassword` prompt `Hetzner API token for <project> (read-only recommended): `; non-TTY → first line of stdin; empty → error; `Ping` before storing; 401 → `token rejected by Hetzner, nothing stored`), `auth list` (columns `PROJECT TOKEN RATE_REMAINING`; TOKEN = `ok|missing|rejected`), `auth remove <project>`, `sync [project…] [-v] [--keep 400d]` (prunes after sync; prints one summary line per project with `-v`; exits 1 if any project failed, others still run).
- Root `Long` explains: what the tool is for (ops check, 30-day review, rotation watch), that it only reads, where tokens and data live, and the first-run steps (`auth set`, `sync`, `schedule install`).

- [x] **Step 1: Write failing tests**
  - `TestRenderFormats`: same Table → table has aligned header; csv first line `a,b`; json parses; `xml` → error containing `table, json, csv`.
  - `TestAuthSetFromStdin`: MockInit keyring, fake API 200 → token stored, project registered, output does not contain token.
  - `TestAuthSetRejected` (Review Focus 3): fake 401 → error `token rejected`, Keychain empty, registry empty.
  - `TestAuthListMissingToken`: registered project, no Keychain entry → row TOKEN `missing`, exit 0.
  - `TestUnknownProject`: `sync nope` → error lists registered names.
- [x] **Step 2: Run** `go test ./internal/cli/...` → FAIL. **Step 3: Implement. Step 4: Run** → PASS.
- [x] **Step 5: Verify help** `go run ./cmd/hcloud-metrics --help` and `auth set --help` show Long + Example.
- [x] **Step 6: Commit** `feat: cli root, auth and sync commands`.

### Task 7: `status` command

**Files:**
- Create: `internal/cli/status.go`
- Test: `internal/cli/status_test.go`

**Interfaces:**
- Consumes: `hetzner.Client` (Servers, Metrics last 10 min, Volumes, FloatingIPs, StorageBoxes), `analyze.Compute/NormalizeCPU/CPUFlag/RatioFlag`, `Render`
- Produces: `func newStatusCmd(env *Env) *cobra.Command`
- Columns (one row per server): `PROJECT SERVER STATUS CPU_AVG CPU_MAX DISK_R DISK_W NET_IN NET_OUT TRAFFIC` (CPU in %, bytes/s humanized e.g. `1.2 MB/s`, TRAFFIC `12.3 GB / 20 TB (0%)`), then sections `VOLUMES` (name, size, attached server name), `FLOATING IPS` (ip, target server name), `STORAGE BOXES` (name, used/capacity %), then `FLAGS` (or `no flags`). Footer line: `no RAM metric from Hetzner — check the server for memory pressure`.
- JSON: `{"collected_at", "projects":[{"name","servers":[…],"volumes":[…],"floating_ips":[…],"storage_boxes":[…],"flags":[…]}]}`; CSV: the server table only.
- A project that errors prints `ERROR <project>: <msg>` on stderr and the rest continue; exit 1 if any failed.

- [x] **Step 1: Write failing tests**
  - `TestStatusFlagsHighCPU`: fake server 2 cores, cpu samples 180 → table shows `90.0%`, FLAGS contains `cpu`.
  - `TestStatusNoServers` (Review Focus 1): fake returns empty server list + one storage box → output contains `no servers`, storage box row, exit 0.
  - `TestStatusFloatingIPTarget`: FIP server_id = 7 → row shows server name of 7.
  - `TestStatusJSON`: `--format json` parses into the documented shape.
- [x] **Step 2–4:** run → FAIL, implement, run → PASS.
- [x] **Step 5: Commit** `feat: status command`.

### Task 8: `history` command

**Files:**
- Create: `internal/cli/history.go`
- Test: `internal/cli/history_test.go` (seeded temp store, no HTTP)

**Interfaces:**
- Consumes: `store.Servers/Samples`, snapshots, `analyze.BucketBy/Compute/NormalizeCPU/CPUFlag/SpikeFlags`
- Produces: `func newHistoryCmd(env *Env) *cobra.Command`; flags `--since` (accepts `Nd`, `Nh`, or Go durations; default `30d`), `--by day|hour` (default `day`), `--server <name>` (matches any server with that name across rotations), `--series cpu,disk,network` (default all).
- Rows: one per (bucket, server): `DAY SERVER CPU_AVG CPU_P95 CPU_MAX DISK_R_P95 DISK_W_P95 IOPS_P95 NET_IN_P95 NET_OUT_P95`; then `EVENTS` (server first seen / deleted, from store, i.e. rotations), then `FLAGS`. If the store has no samples in range: message `no data stored for <project> since <date>; run: hcloud-metrics sync <project>` and exit 0.
- Reads only the store: works offline and for deleted servers.

- [x] **Step 1: Write failing tests**
  - `TestHistorySpansRotation`: server A days 1–3, B days 3–5 → rows for both, EVENTS lists A deleted and B first seen on day 3.
  - `TestHistoryEmpty`: empty store → `run: hcloud-metrics sync`.
  - `TestHistorySpike`: disk write P95 10,10,10,40 → FLAGS has spike on day 4.
  - `TestParseSince`: `30d`→720h, `12h`, `90m`, `x` → error.
- [x] **Step 2–4:** FAIL → implement → PASS.
- [x] **Step 5: Commit** `feat: history command from local store`.

### Task 9: `watch` command

**Files:**
- Create: `internal/cli/watch.go`, `internal/watch/diff.go`
- Test: `internal/watch/diff_test.go`, `internal/cli/watch_test.go`

**Interfaces:**
- Consumes: `hetzner.Client` (Servers, Volumes, FloatingIPs, Metrics last 5 min), `analyze`
- Produces:
  - `type State struct{ Servers map[int64]hetzner.Server; VolumeServer map[int64]*int64; FIPServer map[int64]*int64 }`
  - `type Event struct{ At time.Time; Text string }`
  - `func Diff(prev, cur State, at time.Time) []Event` — texts: `server <name> (<id>) appeared [labels]`, `server <name> labels <old> → <new>`, `server <name> status <old> → <new>`, `server <name> (<id>) deleted`, `floating ip <ip> → <server>`, `volume <name> detached` / `→ <server>`
  - `func newWatchCmd(env *Env) *cobra.Command`; flags `--interval 15s` (min 5s), `--ticks N` (0 = until Ctrl-C; used by tests)
- Each tick: clear screen if stdout is a TTY (`\033[H\033[2J`), print server table as in status, holder of each floating IP and volume, last 20 events, footer `rate limit <remaining>/<limit> · next refresh in 15s`. If `Remaining < 300`, interval doubles (cap 2 min) and footer says so. A failed tick prints the error in the footer and keeps going. Ctrl-C (context cancel) exits 0.

- [x] **Step 1: Write failing tests**
  - `TestDiffRotation`: prev {A app=myapp}, cur {A app=myapp, B app=myapp-pending} → `appeared`; next cur {B app=myapp} → `labels`, `deleted` for A.
  - `TestDiffFloatingIPMoves`: FIP target A → B gives one event naming B.
  - `TestWatchTicks`: fake API, `--ticks 2 --interval 5s` with fake clock/sleep → output contains two tables, exits 0.
  - `TestWatchBacksOff` (Review Focus 4): fake `RateLimit-Remaining: 100` → footer contains `30s`.
- [x] **Step 2–4:** FAIL → implement → PASS.
- [x] **Step 5: Commit** `feat: live watch with rotation events`.

### Task 10: `schedule` command (launchd)

**Files:**
- Create: `internal/cli/schedule.go`, `internal/schedule/plist.go`
- Test: `internal/schedule/plist_test.go`

**Interfaces:**
- Produces:
  - `const Label = "com.github.michaelklapper.hcloud-metrics.sync"`
  - `func Plist(binary, home string, interval time.Duration) ([]byte, error)` — `ProgramArguments` `[binary, "sync", "--home", home]`, `StartInterval` 900, `RunAtLoad` true, `StandardOutPath`/`StandardErrorPath` `<home>/sync.log`, no token, no env vars
  - `func newScheduleCmd(env *Env) *cobra.Command` with `install` (binary = `os.Executable()` resolved via `filepath.EvalSymlinks`; refuse if it lives under a `go-build` temp dir with message `install the binary first: make install`; writes `~/Library/LaunchAgents/<Label>.plist`, then `launchctl bootout gui/<uid>/<Label>` (ignore error) and `launchctl bootstrap gui/<uid> <plist>`), `uninstall` (bootout + remove file), `status` (`launchctl print gui/<uid>/<Label>` summarized: loaded yes/no, last exit code, plus last 5 lines of `sync.log`)
  - launchctl invoked through `var runCommand = exec.CommandContext` so tests can stub it.

- [x] **Step 1: Write failing tests**
  - `TestPlistContent`: parses as XML; contains binary path, `sync`, `--home`, `900`, log path; does not contain `TOKEN`.
  - `TestInstallRefusesGoRunBinary`: binary path in `/var/folders/.../go-build123/exe/` → error `make install`.
- [x] **Step 2–4:** FAIL → implement → PASS.
- [x] **Step 5: Commit** `feat: launchd schedule for sync`.

### Task 11: Skill, README, install

**Files:**
- Create: `skill/hcloud-metrics/SKILL.md`, `README.md`
- Modify: `Makefile` (`install`)

**Interfaces:**
- Consumes: all commands as defined above.

- [x] **Step 1: Makefile `install`:** `go install ./cmd/hcloud-metrics` and `ln -sfn $(CURDIR)/skill/hcloud-metrics $(HOME)/.claude/skills/hcloud-metrics` (mkdir -p the parent).
- [x] **Step 2: SKILL.md** — frontmatter `name: hcloud-metrics`, `description:` "Checks Hetzner Cloud metrics for myapp and shop projects with the hcloud-metrics CLI: current status during operations, 30-day history review, and live watch during deploys or server rotations; finds CPU, disk, network, traffic and storage bottlenecks. Use when asked about server load, performance, bottlenecks, metrics, or to watch a deploy/rotation." Body sections:
  - Projects and naming (`<app>-<env>`); `hcloud-metrics auth list` first to see which exist.
  - Recipes: **ops check** → `status --format json <project>`; **30-day review** → `sync <project>` then `history <project> --since 30d --format json`, summarize per day, name flagged days and rotations; **during deploy/rotation** → the owner runs `! hcloud-metrics watch <project>` in their terminal (it redraws; Claude should not run it in the background), Claude can poll `status` between steps instead.
  - Reading results: CPU is normalized to 0–100 % of the whole server; 80 % thresholds; disk/network spikes are relative to the range median; **no RAM metric** — if CPU and disk look fine but the app is slow, check memory on the server or the app's own metrics; traffic counter resets with the billing period.
  - Rules: read only; never ask for, print or paste tokens — to add a project, tell the owner to run `! hcloud-metrics auth set <project>` with a read-only token from the Hetzner console (Security → API tokens); exit 1 means at least one project failed, read stderr.
- [x] **Step 3: README.md** — what/why, install (`make install`), first run (`auth set`, `sync`, `schedule install`), command overview table, data locations, read-only token note, how history survives rotations, limits (30-day Hetzner retention before first sync, no RAM).
- [x] **Step 4: Verify:** `make lint test build`; `./hcloud-metrics --help`, `./hcloud-metrics history --help` print Long + Examples; `ls -l ~/.claude/skills/hcloud-metrics` after `make install` points into the repo.
- [x] **Step 5: Commit** `docs: skill, README and install target`.

### Task 12: Live check against myapp-staging (owner present)

- [x] **Step 1:** Owner runs `! hcloud-metrics auth set myapp-staging` with a read-only token.
- [x] **Step 2:** `hcloud-metrics auth list` → `ok`; `hcloud-metrics status myapp-staging` shows the server, volume, floating IP target, storage box.
- [x] **Step 3:** `hcloud-metrics sync myapp-staging -v` → samples > 0; second run inserts only new samples; `history myapp-staging --since 7d` shows days.
- [x] **Step 4:** Note any field Hetzner returns differently from the fakes; fix with a test first.
- [x] **Step 5:** `hcloud-metrics schedule install` then `schedule status` → loaded.
