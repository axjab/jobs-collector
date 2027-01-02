# Background mode, doctor, stop, logs

## Context

The user wants `jobs-collector -d` to run the daemon in the background and `jobs-collector doctor` to report daemon health and the surrounding environment. They also approved: `jobs-collector stop`, `jobs-collector logs [-f]`, `doctor --json`, and a shipped systemd unit. Settled choices: the background log is `{paths.state_dir}/jobs-collector.log`, rotated at 10 MiB with one old file; doctor **always** checks the network (no flag to disable or enable it); doctor exits 1 when the daemon is not running.

The working tree already holds another session's uncommitted work (`internal/daemon/daemon.go`, `daemon_test.go`, `internal/registry/registry.go`, docs, `internal/workday`, `internal/avature`, `internal/fetch`). Edit on top of it; never revert it or include it in a commit. Linux only (`syscall.Dup3`, `/proc`), as `docs/INSTALL.md` already requires.

## Approach

Steps 1–3 are prerequisites. Steps 4, 5 and 6 then depend only on those; step 7 is independent.

### 1. Lock identity and read-only state access (`internal/state`)

Today `state.Open` takes an exclusive `flock` on `{state_dir}/lock` but records no owner, and there is no way to read state without locking it.

New file `internal/state/lock.go`:

```go
type LockInfo struct {
    PID        int    `json:"pid"`
    StartedAt  string `json:"started_at"`            // daemon.formatTime layout
    Mode       string `json:"mode"`                  // ModeDaemon | ModeOnce | ModeTargeted
    HealthAddr string `json:"health_addr,omitempty"` // actual bound address
    LogPath    string `json:"log_path,omitempty"`    // non-empty only for -d
}
const ( ModeDaemon = "daemon"; ModeOnce = "once"; ModeTargeted = "targeted" )

type LockStatus struct { Held bool; Info *LockInfo } // Info nil when empty or unparsable

func (s *Store) WriteLockInfo(info LockInfo) error
func InspectLock(stateDir string) (LockStatus, error)
func HoldsLock(stateDir string, pid int) (bool, error)
```

- `WriteLockInfo`: marshal, `Truncate(0)`, `WriteAt(data, 0)` on `s.lockFile`.
- `InspectLock`: open `{stateDir}/lock` with `O_RDONLY`; never create it. Missing file → `LockStatus{}`, nil. Try `LOCK_SH|LOCK_NB`: success → unlock, `Held: false`; `EWOULDBLOCK` → `Held: true`. Read and parse the contents in both cases: info present on a free lock means the last owner died uncleanly. Return other errors wrapped with `%w`.
- `HoldsLock`: `os.Stat` the lock file, then `os.Stat` each entry of `/proc/<pid>/fd` and compare with `os.SameFile`. Missing `/proc/<pid>` → `false, nil`. Skip entries that vanish. Return permission errors.
- `Store.Close`: `Truncate(0)` the lock file before `LOCK_UN`.
- `Open`: on `EWOULDBLOCK`, retry up to 3 attempts 50 ms apart before returning the existing `state: lock held on ...` error. Reason: an `InspectLock` probe holds a shared lock for an instant and must not make a starting daemon fail.

In `store.go`, move everything in `Open` from `statePath := ...` through `validateState` into `func Load(stateDir string) (st *State, exists bool, err error)`. It takes no lock and never writes; a missing file returns `freshState(), false, nil`. `Open` calls it and releases the lock on error. Keep all error strings. Reading without the lock is safe because `Save` renames atomically.

### 2. Run options and readiness (`internal/daemon`)

```go
type RunOptions struct {
    Once, Full bool
    LogPath    string
    Ready      func() // called once, after startup succeeded
}
func Run(ctx context.Context, cfg config.Config, opts RunOptions, stderr io.Writer) error
```

- `Run` calls `registry.Build`, then `runWithProvidersSinkTarget` directly. In that function replace the `once, full bool` parameters with `opts RunOptions`. Its other production caller, `targeted.go` `runTargetWithProviders`, passes `RunOptions{Once: true}`.
- `run`, `runWithProviders` and `runWithProvidersSink` are then used only by tests. Move them to `internal/daemon/daemon_test.go` with unchanged signatures, building `RunOptions{Once: once, Full: full}`. Test callsites need no edits.
- Update the only `daemon.Run` caller, `cmd/jobs-collector/main.go` `runDaemon`.
- Immediately after `state.Open` succeeds, call `store.WriteLockInfo` with `os.Getpid()`, `formatTime(now())`, the mode (`target != nil` → targeted, else `Once` → once, else daemon) and `opts.LogPath`. After the health listener binds, write it again with `HealthAddr: srv.Addr()`. A write error is fatal, like other state I/O errors.
- Call `opts.Ready` (if non-nil) after the health-server block and before the `switch` that starts the run.

### 3. Background log (`internal/bglog`, new; nothing in the repo rotates or follows files)

```go
const MaxBytes = 10 << 20
func Path(stateDir string) string // filepath.Join(stateDir, "jobs-collector.log")
func Open(path string, maxBytes int64, onRotate func(*os.File) error) (*Writer, error)
func (w *Writer) Write(p []byte) (int, error)
func (w *Writer) Close() error
func Print(ctx context.Context, path string, lines int, follow bool, out io.Writer) error
```

- `Open`: `O_CREATE|O_APPEND|O_WRONLY`, mode 0640; initial size from `Stat`.
- `Write`: if size > 0 and size + len(p) > maxBytes, rename `path` to `path + ".1"` (replacing it), open a new file, call `onRotate(newFile)`, close the old file. If any rotation step fails, keep writing to whichever file is open, append one JSON line with the standard keys (`level` `warn`, `event` `log_rotate_failed`, plus `error`), and reset the size counter to 0 so the next attempt comes only after another `maxBytes`.
- No mutex: `termui.Output` already serializes writes. State that in the type comment.
- `Print`: open the file and read it whole (size is capped), keeping only complete lines. Write the last `lines`; if there are fewer, take the remainder from `path + ".1"` when it exists. With `follow`, poll every 500 ms: first check whether `path` is still the same file (`os.SameFile`), then copy new complete lines from the open file, then switch to the new file from offset 0 if it had changed. Return nil on context cancellation. A missing file returns an error satisfying `errors.Is(err, os.ErrNotExist)`.

### 4. CLI: `-d`, `stop`, `logs` (`cmd/jobs-collector`)

**Parsing (`main.go`).** Recognize the commands `doctor`, `stop` and `logs` next to `run` and `validate`. Add bool flags `d`, `json` and `f` to `parseCLIFlags`. Directly after help handling, before config resolution, reject with exit 2:

| Condition | stderr |
| --- | --- |
| `-d` with a command other than `run` or none | `jobs-collector: -d is only valid when starting the daemon` |
| `-d` with `--once` or `--full` | `jobs-collector: -d cannot be used with --once or --full` |
| `run -d <posting-url>` | `targetedRunUsageError(stderr, "-d cannot be used with a posting URL")` |
| `--json` without `doctor` | `jobs-collector: --json is only valid with doctor` |
| `-f` without `logs` | `jobs-collector: -f is only valid with logs` |

In the existing default branch, change the `--once`/`--full` rejection condition from `command == "validate"` to `command != ""`. Both `jobs-collector -d` and `jobs-collector run -d` start background mode.

**Parent (`background.go`, `startBackground`).**
1. Load the config; on error print `jobs-collector: <err>` and exit 1.
2. `state.InspectLock`; if held, print `jobs-collector: already running (pid N)` (omit the PID when unknown) to stderr and exit 1, without touching the log.
3. Create the state directory (0750) and open `bglog.Path(<absolute state_dir>)` for append.
4. Start `os.Executable()` with args `run`, `--config=<resolved.Path>`; stdin nil; stdout and stderr set to the log file; `ExtraFiles` holding the write end of an `os.Pipe`; environment plus `JOBS_COLLECTOR_READY_FD=3`; `SysProcAttr{Setsid: true}`. Keep the working directory: relative `paths.*`, `filter_file` and credentials paths resolve from it.
5. Close the parent's write end and read the pipe to EOF. `ready\n` → success. `error: <msg>\n` → wait for the child, print `jobs-collector: <msg>`, exit 1. EOF with nothing → wait, print `jobs-collector: background process exited before it was ready; see <log>`, exit 1. No timeout: every startup step is already bounded.
6. On SIGINT/SIGTERM while waiting, send SIGTERM to the child, wait for it, and exit 130.
7. On success print to stdout and exit 0:
   ```text
   jobs-collector: running in background (pid N)
   jobs-collector: log: <path>
   jobs-collector: stop with: jobs-collector stop
   ```
   Append ` --config <path>` to the stop hint when the config came from `--config`.

**Child.** In `runResolvedConfig`, when neither once nor full is set and `JOBS_COLLECTOR_READY_FD` is set: unset the variable and mark the descriptor close-on-exec (hooks inherit the environment), then load the config and open the `bglog.Writer`. Its `onRotate` uses `syscall.Dup3` to point descriptors 1 and 2 at the new file, so panics stay in the current log. Run through `runDaemonFunc` with that writer as stderr; it has no `Fd` method, so `termui` passes the JSON lines through unchanged. `Ready` writes `ready\n` and closes the pipe. Any error before that writes `error: <msg>\n` and closes it.

**`stop` (`stop.go`).** Load the config, then `InspectLock`:
- Not held → stdout `jobs-collector: not running`, exit 0.
- Held, no info → retry for 1 s, then stderr `jobs-collector: lock is held by a process that recorded no PID; stop it manually`, exit 1.
- Mode is not `daemon` → stderr `jobs-collector: a one-shot run (pid N) holds the lock; not stopping it`, exit 1.
- Otherwise call `os.FindProcess(pid)` first, then `state.HoldsLock`. This order, plus the descriptor check, prevents signalling a reused PID or a PID from another container. If it returns false, inspect again: now free → `not running`, exit 0; still held → stderr `jobs-collector: pid N does not hold the lock from here (different PID namespace?)`, exit 1.
- Send SIGTERM, treating `os.ErrProcessDone` as sent. Poll `InspectLock` every 100 ms until the lock is free or has a different PID → stdout `jobs-collector: stopped (pid N)`, exit 0. After 30 s → stderr `jobs-collector: pid N is still shutting down after 30s`, exit 1. Never send SIGKILL.
- Permission errors → stderr `jobs-collector: permission denied for pid N; run as the user that owns the daemon`, exit 1.

**`logs` (`logs.go`).** Load the config and call `bglog.Print` with 100 lines, writing through `termui.NewOutput(stdout)` (readable on a terminal, raw JSON when piped). Use `signal.NotifyContext`; Ctrl-C exits 0. Missing log → stderr `jobs-collector: no background log at <path>; a systemd service logs to the journal (journalctl -u jobs-collector)`, exit 1.

### 5. `doctor`

New package `internal/doctor` owns the checks; `cmd/jobs-collector/doctor.go` resolves the config and renders.

```go
type Status string // "ok" | "warn" | "fail" | "skip"
type Check struct { Name string `json:"name"`; Status Status `json:"status"`; Message string `json:"message"` }
type Report struct { Status Status `json:"status"`; Checks []Check `json:"checks"` } // worst status, ignoring skip
type Options struct {
    ConfigPath  string
    Now         func() time.Time
    CheckStream func(context.Context, config.Config) (exists bool, err error) // nil → natsdeliver
}
func Run(ctx context.Context, cfg config.Config, opts Options) Report
```

Doctor is read-only: it creates no files, publishes nothing, sends no notification and fetches no source page. It emits these checks in this order:

| Name | Rules |
| --- | --- |
| `config` | Built by the CLI. Ok: path, source and `describeFilter`. Resolve or load error → fail and the report ends there. |
| `environment` | Ok. Lists the **names** of set `JOBS_COLLECTOR_*` variables, never values, and says the daemon may have been started with different ones. |
| `sources_config` | `registry.Build(cfg)` error → fail; otherwise ok with the source count. |
| `daemon` | Held by mode `daemon` → ok: `running in background` or `in foreground`, PID, start time, log path. Same, but config file mtime is later than `StartedAt` → warn `config changed since start; restart to apply`. Held without info → warn. Held by another mode → fail `not running; one-shot run (pid N) holds the lock`. Free → fail `not running`; with leftover info, add `pid N exited without a clean shutdown`. Inspect error → fail; for permission errors say to run doctor as the daemon's user. |
| `health` | Skip if the daemon is not running or `HealthAddr` is empty. `GET http://<HealthAddr>/health`, 3 s timeout, no proxy; decode the body on 200 and 503. `ok` → ok; `starting` → warn; `stale` → warn (this happens during a normal long full pass; `activity` catches real stalls); `degraded` → fail with the reason; anything else or a request error → fail. |
| `state` | `state.Load` error → fail. Missing → ok `no state yet`. Otherwise seen and pending counts. Running and a configured source lacks `backfill_done` → warn, naming the sources. |
| `activity` | Skip if not running. Age = now minus the later of `state.json` mtime and `StartedAt`. Older than max(15 min, 10 × `fast_interval_seconds`) → fail `no state update for <age>`; otherwise ok. |
| `outbox` | Skip if state failed to load. Count and the sum of `len(Event)` against `delivery.outbox` caps: at a cap → fail; ≥ 80% → warn; any entry with `attempts > 0` → warn with the count; any entry whose sink differs from `delivery.mode` → warn `N pending deliveries target <sink> and will be marked failed`. |
| `state_dir`, `spool_dir` | `syscall.Access` for write and execute (mode 3). Missing: fail if the daemon is running; otherwise test the nearest existing parent → ok `will be created` or fail. Owner UID differs from the current UID → warn that permissions were checked as the wrong user. |
| `disk` | `syscall.Statfs` on both directories (nearest existing parent), lower `Bavail * Bsize` wins: < 10 MiB fail, < 100 MiB warn. |
| `hook`, `alert_cmd` | Emitted only when the command is configured. `exec.LookPath(argv[0])`; for `hook`, join a relative path containing `/` to `state_dir` first, because the hook runs there. Not found → fail. |
| `nats` | Only when `delivery.mode` is `nats`. Error → fail; stream missing → warn `stream <name> does not exist yet; the daemon creates it`. |
| `source:<id>` | Connection check of `base_url` from the source options (all four adapters use that key). Unreachable → warn, but if every source is unreachable, all become fail. |
| `notify:<index>` | Connection check of the channel URL. Unreachable → warn (notifications are best-effort). Print only the host: the ntfy topic is private. |

- Connection check: resolve the proxy with `http.ProxyFromEnvironment` as the daemon's clients do. Without a proxy, open TCP and, for https, complete a verified TLS handshake. With a proxy, open TCP to the proxy only and report `proxy <host> reachable; site not checked`. Default ports: https 443, http 80, socks5 1080.
- Run `nats`, `source:*` and `notify:*` concurrently with a 5 s timeout each, writing into preallocated slots so the order is stable.
- Add `func (p *Publisher) CheckStream(ctx context.Context) (bool, error)` to `internal/natsdeliver`: validate options, connect with `ensureConnectedLocked`, call `StreamInfo`, reuse `checkStreamSubjects`. `nats.ErrStreamNotFound` → `false, nil`. Never create the stream; do not use `EnsureStream`, which does. Wrap errors with `wrapSanitized` so credentials stay redacted.
- Text output: one `<status> <name> <message>` line per check, columns aligned, status colored through `colorprofile.NewWriter` and lipgloss as in `summary.go`, then `Result: <status>`. `--json`: one indented `Report` plus newline on stdout, including when the config fails.
- Exit codes: 0 for ok or warn, 1 for fail (including no config found), 2 for usage errors.

### 6. Help text

Add `-d`, `doctor [--json]`, `stop` and `logs [-f]` to `printShortUsage` (`help.go`) and `manpage.txt`, including exit codes, the log path and rotation, that `-d` does not survive a reboot, and that systemd must run the foreground form. `just run -d` already works: `tools/run.sh` forwards arguments starting with `-`.

### 7. systemd unit

Create `deploy/jobs-collector.service` with exactly the unit in `docs/INSTALL.md` §7. Replace the inline copy there with `sudo install -m 0644 deploy/jobs-collector.service /etc/systemd/system/` so only one copy exists; keep the notes below it. `ExecStart` stays foreground, without `-d`.

## Critical files & anchors

- `internal/state/store.go` — `Open`, `Close`: lock lifecycle and the block to extract into `Load`.
- `internal/daemon/daemon.go` — `runWithProvidersSinkTarget`: lock-info writes, health bind, `Ready` call.
- `cmd/jobs-collector/main.go` — `run`, `runResolvedConfig`, `runDaemonFunc`: flag validation and the child branch.
- `internal/natsdeliver/natsdeliver.go` — `ensureStreamLocked`: the read-only half is the model for `CheckStream`.
- `cmd/jobs-collector/main_test.go` — `TestRunTargetedUsageErrors`, `writeCLIConfig`: patterns for the new CLI tests.

## Verification

Tests (offline; `httptest` and fakes only):

- `internal/state`: lock info round-trips while held; a closed store reports free with nil info; leftover info on a free lock is returned; `HoldsLock` is true for `os.Getpid()` while open and false for the parent PID; `InspectLock` on an empty directory creates nothing; `Load` works while another store holds the lock.
- `internal/bglog`: with `maxBytes` 100, writes rotate, `.1` holds the older lines and no line is lost; `Print` with follow delivers lines written before and after a rotation exactly once.
- `internal/doctor`: table tests for running, not running, one-shot holder, each health status, stalled activity (injected `Now`), a just-restarted daemon with old state (must not fail), outbox at cap, sink mismatch, unwritable directory (skip when root), one versus all sources unreachable, missing NATS stream. Assert that JSON output contains neither an ntfy topic nor an environment value.
- `cmd/jobs-collector`: every usage error in the step 4 table leaves the state directory absent. Add a `TestMain` that calls `os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))` when `JOBS_COLLECTOR_TEST_MAIN=1`, so the test binary can be the background child. With a source pointing at an `httptest` server and `notifications.channels: []`: `-d` returns 0 and prints a PID; a second `-d` returns 1 with `already running`; `stop` returns 0 and the lock is free; a second `stop` prints `not running`. With `health.addr` already bound: `-d` returns 1 and stderr contains `listen health.addr`. Always stop the child in `t.Cleanup`.

```sh
just test ./internal/state ./internal/bglog ./internal/doctor ./internal/natsdeliver ./internal/daemon ./cmd/jobs-collector
just check
systemd-analyze verify deploy/jobs-collector.service   # a missing /usr/local/bin binary is the only acceptable complaint
```

End to end, in a real terminal, without touching a bank site:

```sh
just build
export T=$(mktemp -d); echo "$T"
mkdir "$T/www"
python3 -m http.server 18999 --bind 127.0.0.1 --directory "$T/www" >/dev/null 2>&1 &
# Write $T/config.json: the validCLIConfig JSON from main_test.go with state_dir/spool_dir
# under $T, base_url http://127.0.0.1:18999, channels [], health.addr 127.0.0.1:18080
bin/jobs-collector doctor --config $T/config.json; echo $?         # daemon: fail "not running"; exit 1
bin/jobs-collector -d --config $T/config.json; echo $?             # PID, log path, stop hint; exit 0
bin/jobs-collector doctor --config $T/config.json; echo $?         # daemon ok, source:rbc ok, state warn (baseline pending); exit 0
bin/jobs-collector doctor --json --config $T/config.json | jq -e '.status == "warn"'
bin/jobs-collector logs --config $T/config.json                    # includes the "daemon started" line
```

Then close that terminal, open another, set `T` to the printed path, and confirm `doctor` still reports the same PID and `daemon` ok (the Python server may have died with the terminal, which turns `source:rbc` into fail). Finally run `stop` (exit 0, the log ends with `run_done`) and kill the Python server.

## Assumptions & contingencies

- `stop` exits 0 when nothing is running, so scripts can call it repeatedly.
- `logs` shows 100 lines; there is no flag to change it.
- `stop` needs a loadable config to find the state directory. If the config was broken after startup, it prints the config error and exits 1.
- If `doctor` reports `health` as `starting` in the end-to-end run, the first cycle is still retrying the fake source. Wait for it to finish; the expected overall result is still `warn`.
- If the other session has changed `runWithProvidersSinkTarget` by the time this starts, keep its changes and apply step 2 to the new shape. The requirements are the two lock-info writes and calling `Ready` after the health bind.
