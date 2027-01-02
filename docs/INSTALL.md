# jobs-collector installation playbook

Scope: install the daemon from source on a Linux host with systemd. The repo has
no installer or systemd unit yet (`deploy/` is empty; installation on other hosts
is roadmap work), so steps marked **[admin-created]** are files you create from
the templates below. Only the daemon binary and config are required; NATS and
ntfy are optional.

Contracts are authoritative in `docs/SPEC.md`.

## 1. Prerequisites

| Requirement | Needed when | Check |
| --- | --- | --- |
| Linux x86_64/arm64, systemd | Always | `systemctl --version` |
| Go 1.26+ | Build host only | `go version` |
| `just` | Recommended; `just check`/`just build` wrapper | `just --version` |
| Git | Always | `git --version` |
| NATS server with JetStream | Only if `delivery.mode: "nats"` | — |
| Network access to `jobs.rbc.com` | RBC source enabled | — |
| Network access to ntfy endpoint | Notifications enabled | — |

Build dependencies are resolved through the Go module cache; `go mod download`
is not run by the justfile, so the first build needs network access or a
populated module cache.

## 2. Build and verify on the build host

```sh
cd /path/to/jobs-collector
just check        # justfile interface, docs, shell scripts, gofmt, build, vet, offline tests
just build        # produces bin/jobs-collector
test -x bin/jobs-collector
```

`just check` makes zero live network calls. If `just` is unavailable:

```sh
gofmt -l . && go vet ./... && go test ./... && go build -o bin/jobs-collector ./cmd/jobs-collector
```

The binary is the deliverable; `cmd/jobs-collector-notify` is only for
`just notify-test` and does not need to be installed.

## 3. Create service account and directories

```sh
sudo useradd --system --home-dir /var/lib/jobs-collector --shell /usr/sbin/nologin jobs-collector
sudo install -d -m 0750 -o jobs-collector -g jobs-collector /var/lib/jobs-collector
sudo install -d -m 0750 -o jobs-collector -g jobs-collector /var/lib/jobs-collector/spool
sudo install -d -m 0750 -o root -g jobs-collector /etc/jobs-collector
```

The daemon creates `paths.state_dir` and `paths.spool_dir` itself (mode `0750`),
but their parent must be writable by the service user. It writes only inside
those two paths (plus `lock` and `state.json` in `paths.state_dir`); hook
commands it invokes
inherit its privileges. `/etc/jobs-collector` must be readable by the service
user.

`paths.spool_dir` is the local spool: a producer-owned publication directory,
not an inbound queue. It stays under `/var/lib/jobs-collector` because local
spool files are retained authoritative output, not transient `/var/spool` work.
Spool consumers must treat it as read-only; see the spool consumer contract in
`docs/SPEC.md`.

## 4. Install the binary

```sh
sudo install -m 0755 -o root -g root bin/jobs-collector /usr/local/bin/jobs-collector
```

## 5. Configure

```sh
sudo cp etc/config.yaml /etc/jobs-collector/config.yaml
sudo chown root:jobs-collector /etc/jobs-collector/config.yaml
sudo chmod 0640 /etc/jobs-collector/config.yaml
sudoedit /etc/jobs-collector/config.yaml
```

YAML (`.yaml` or `.yml`) is the canonical config format; `.json` remains
accepted by filename suffix.

Decisions to make in the config:

- **Delivery mode** — the example ships with `delivery.mode: "nats"`. Pick one:
  - **Local spool (simplest, no broker):** set `delivery.mode: "spool"`, keep
    `delivery.hook.cmd: []` (in spool mode the event file in `paths.spool_dir`
    is the delivery), or set `delivery.hook.cmd` to an argv array invoked as
    `<cmd> <event_id> <abs event path> <sha256>` from `paths.state_dir`; hook
    exit 0 acknowledges delivery. NATS fields can remain empty.
  - **NATS JetStream:** keep `delivery.mode: "nats"`, set `delivery.nats.url`
    (`nats://` or `tls://`), `delivery.nats.stream`,
    `delivery.nats.subject_prefix`; `delivery.hook.cmd` must be empty. In NATS
    mode the local spool file is an audit copy, not the delivery sink. The
    daemon creates the stream on first publish if missing (file storage, 1
    replica, subjects `<prefix>.>`); an existing stream with a different subject
    filter is a fatal incompatibility. If using credentials, set
    `delivery.nats.creds_file` to a path readable by `jobs-collector` (mode
    `0600`, owner `jobs-collector`).
- **Directories:** set `paths.state_dir: "/var/lib/jobs-collector"` and
  `paths.spool_dir: "/var/lib/jobs-collector/spool"` for the system install.
- **Sources:** remove or keep the example `rbc` slices. `base_url`, slice names,
  and `keywords`/`selected_fields` are adapter options.
- **Filter:** `etc/config.yaml` leaves the optional posting `filter` and
  `filter_file` commented out, so every discovered posting emits unless a
  default `filter.yaml` or `filter.yml` sits next to the config file (startup
  discovers it and logs `filter_file_discovered`; if both exist, config load
  fails). Uncomment and edit the inline `filter` mapping, or set `filter_file`
  to a standalone mapping such as `./filter.yaml` or `./filter.yml` (mutually
  exclusive with inline `filter`; relative paths resolve from the daemon working
  directory). A generic standalone example is at `etc/filter.yaml`; install it
  as `/etc/jobs-collector/filter.yaml` to enable default discovery.
  `filter_file` is re-read at each pass boundary so valid edits take effect
  without restarting and logs `filter_reloaded` (`new posting filter detected
  and loaded`), while bad or missing updates keep the previous filter and log
  `filter_reload_failed`. Non-matching and excluded postings are recorded
  filtered and never notified. See `docs/SPEC.md` Posting filter.
- **Notifications:** the example sends to the public ntfy topic
  `https://ntfy.sh/jobs-alert`. Change it to a private topic you control, or set
  `notifications.channels: []` to disable them. Notifications are best-effort
  and never affect event delivery or exit codes.
- **Health:** keep `health.addr: "127.0.0.1:8080"` for a local probe, change the
  port if occupied, or set it to `""` to disable. A bind failure is fatal.
- **Intervals:** example defaults are `polling.fast_interval_seconds: 45`,
  `polling.full_interval_seconds: 3600`, `delivery.max_age_seconds: 86400`.
  `polling.backfill_emit: false` records existing postings on first full pass
  without emitting events; set `true` only if you want the initial crawl
  emitted.
- **Unknown fields are rejected**, as is any malformed value. The daemon
  validates the config before creating or touching state/spool paths, so a bad
  config has no side effects.

Secrets and overrides: any leaf key except `filter`/`filter_file` can be set via
`JOBS_COLLECTOR_<UPPER_PATH>` where `<UPPER_PATH>` is the dotted config path
upper-cased with underscores (e.g. `JOBS_COLLECTOR_DELIVERY_NATS_URL`,
`JOBS_COLLECTOR_NOTIFICATIONS_CHANNELS` as a JSON array). Override the inline
`filter` mapping with `JOBS_COLLECTOR_FILTER` holding YAML (JSON is valid YAML),
or set `JOBS_COLLECTOR_FILTER_FILE` to the hot-reloaded filter file path; these
two are mutually exclusive and either overrides the config file's
`filter`/`filter_file`. Nested filter variables are not supported. To
keep secrets out of the environment, set the `_FILE` companion (e.g.
`JOBS_COLLECTOR_DELIVERY_NATS_URL_FILE`,
`JOBS_COLLECTOR_NOTIFICATIONS_CHANNELS_FILE`) pointing to a file readable by the
service user, mode `0600`. Setting both `VAR` and `VAR_FILE` is an error. The
config file is always required.

## 6. Pre-install smoke test

Run as the service user with the service stopped. Do **not** run this while the
systemd unit is active: the daemon holds an exclusive non-blocking `flock` on
`{paths.state_dir}/lock`, and a second instance exits `1` with `state: lock held`.

```sh
sudo -u jobs-collector /usr/local/bin/jobs-collector --config /etc/jobs-collector/config.yaml --once --full
echo $?    # 0 = cycle completed; 1 = fatal (config/state/I/O/lock/NATS incompatibility/health bind); 2 = usage
sudo -u jobs-collector test -d /var/lib/jobs-collector/spool && echo spool-ok
```

This performs a real network pass against configured sources. Expect exit `0`
even when individual items or deliveries fail (retried or expired per the
delivery deadline); only fatal errors return `1`. For a no-network check of the
binary interface, `jobs-collector --help` prints the embedded man-style long
help, `jobs-collector -h` prints short usage, and both exit `0`.
`jobs-collector validate --config /etc/jobs-collector/config.yaml` validates and
prints the resolved config/filter summary; `jobs-collector run --config ...`
starts silently after validation. Bare `jobs-collector` on a terminal prompts
with verbatim options `yes`, `no`, `help`; without a terminal it prints usage
and exits `2`. Without `--config`, the daemon searches
`JOBS_COLLECTOR_CONFIG`, current directory `config.yaml`/`.yml`/`.json`, XDG
config `${XDG_CONFIG_HOME:-$HOME/.config}/jobs-collector/config.yaml`/`.yml`/`.json`,
and `/etc/jobs-collector/config.yaml`/`.yml`/`.json`, first existing wins.

Optional live notification test (sends a real message; not part of `just check`):

```sh
just notify-test /etc/jobs-collector/config.yaml --list
just notify-test /etc/jobs-collector/config.yaml --type anomaly
```

## 7. Create the systemd unit **[admin-created]**

`/etc/systemd/system/jobs-collector.service`:

```ini
[Unit]
Description=jobs-collector job posting watcher
Wants=network-online.target
After=network-online.target
# Add after nats.service if using NATS mode with a local broker.

[Service]
Type=simple
User=jobs-collector
Group=jobs-collector
ExecStart=/usr/local/bin/jobs-collector --config /etc/jobs-collector/config.yaml
Restart=on-failure
RestartSec=5
KillSignal=SIGTERM
TimeoutStopSec=30
EnvironmentFile=-/etc/jobs-collector/env
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=/var/lib/jobs-collector

[Install]
WantedBy=multi-user.target
```

Notes:

- `SIGTERM` finishes the current atomic step, saves state, and exits `0`, so
  normal restarts do not lose in-flight work.
- `EnvironmentFile` is optional (`-` prefix) and holds `JOBS_COLLECTOR_*`
  overrides. Keep it mode `0600`, owner `root`, or prefer `_FILE` secret paths.
- `ProtectSystem=strict` + `ReadWritePaths` confines the daemon to
  `paths.state_dir`/`paths.spool_dir`. If `delivery.hook.cmd` or
  `notifications.alert_cmd` needs to write elsewhere, add those paths to
  `ReadWritePaths` or relax the hardening.
- Make `TimeoutStopSec` larger than `delivery.hook.timeout_seconds` (default 60) if the
  hook may be slow; otherwise systemd may SIGKILL before graceful shutdown.
  30 s is enough only when hooks are fast or absent.

## 8. Start and verify

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now jobs-collector.service
sudo systemctl status jobs-collector.service
```

The process is non-TTY under journald, so stderr is the canonical JSON log
stream:

```sh
journalctl -u jobs-collector -o cat | tail -20 | jq .
```

Expected on startup: `run_start`, `health_listening` (if `health.addr` set),
then `full_pass`/`fast_pass`. In NATS mode a successful startup connect and
stream setup also log `nats_stream_ready`. On a new posting: `event_emitted` followed by
`event_spooled` (spool, no hook), `hook_ok`, or `nats_published`.

Check health:

```sh
curl -fsS http://127.0.0.1:8080/health | jq .
```

Status codes: `starting` 503 until the first full cycle completes (may take as
long as the full pass), `ok` 200 once recent and undegraded, `stale` 503 when
the last successful cycle is older than `2 * polling.fast_interval_seconds` (503 also
for `outbox_full` or `nats_unavailable`). In NATS mode
`delivery.nats_connected` reports the broker connection.

Verify emergency stop/start once:

```sh
sudo systemctl restart jobs-collector.service
journalctl -u jobs-collector -n 5 --no-pager
```

## 9. Optional NATS setup

Only needed for `delivery.mode: "nats"`:

- Run a single-node NATS server with JetStream file storage enabled, reachable
  at `delivery.nats.url`. Single-node durability is the intended first
  deployment; broker host/disk loss is outside the first implementation.
- The stream is created automatically after a successful startup connect (and
  again on first publish) with subjects `<delivery.nats.subject_prefix>.>` and
  file storage, replica 1. Startup stream setup success logs
  `nats_stream_ready` at info with `stream`; failure logs `nats_stream_failed`
  and stays non-fatal, with publish retrying it. Do not pre-create it with a
  different subject filter — the daemon refuses to mutate an incompatible
  stream and publish fails until the stream or config is fixed.
- Payload is the exact event JSON on subject `<prefix>.<source>`, with
  `Content-Type: application/json` and `Nats-Msg-Id: <event_id>`. `Nats-Msg-Id`
  suppresses publisher retries only within the stream's duplicate-tracking
  window (NATS default: 2 minutes for the daemon-created stream), and `PubAck`
  confirms stream storage rather than downstream processing. Consumers must be
  idempotent by `event_id`: a crash after publish but before state save can
  republish the same event. Delivery is at-least-once within
  `delivery.max_age_seconds`; expired events are deliberate accepted loss.
- If NATS is unreachable at startup the daemon keeps running, logs
  `nats_unavailable`, reports health degraded, and accumulates pending
  deliveries until `delivery.outbox.max_events` (1000) or
  `delivery.outbox.max_bytes` (64 MiB) is reached, then pauses discovery
  (`outbox_full`).
- In NATS mode, terminal event files older than
  `delivery.event_retention_seconds` (7 days) in `paths.spool_dir` are removed
  by cleanup; pending and unknown files are never removed.

## 10. Upgrades

**Breaking event change:** events are now `{"event_id", "job"}` per
`docs/job.v1.schema.json` instead of `{"event_id", "detected_at", "source",
"posting"}`. Update every consumer before upgrading the daemon: one that
validates the old shape strictly rejects every new event. Events already queued
in the outbox are still delivered in the old shape. State needs no migration.

```sh
# On the build host
just check && just build
# Backup state first
sudo systemctl stop jobs-collector
sudo cp -a /var/lib/jobs-collector /var/backups/jobs-collector-$(date +%F)
sudo install -m 0755 -o root -g root bin/jobs-collector /usr/local/bin/jobs-collector
sudo systemctl start jobs-collector
curl -fsS http://127.0.0.1:8080/health
```

This release renames `paths.inbox_dir` to `paths.spool_dir`, the environment
override `JOBS_COLLECTOR_PATHS_INBOX_DIR` to
`JOBS_COLLECTOR_PATHS_SPOOL_DIR`, and bumps state to version 4. Upgrade steps:

```sh
sudo systemctl stop jobs-collector
sudo cp -a /var/lib/jobs-collector /var/backups/jobs-collector-$(date +%F)
sudo mv /var/lib/jobs-collector/inbox /var/lib/jobs-collector/spool
# Edit /etc/jobs-collector/config.yaml: paths.inbox_dir -> paths.spool_dir
# Update any JOBS_COLLECTOR_PATHS_INBOX_DIR override.
sudo install -m 0755 -o root -g root bin/jobs-collector /usr/local/bin/jobs-collector
sudo systemctl start jobs-collector
```

Version 3 state and pending paths migrate to version 4 on load/startup; pending
deliveries are reconstructed into `paths.spool_dir` if needed. Older binaries
cannot read version 4 state, so rollback requires restoring the state backup
and the previous binary/config.

The state file is `{paths.state_dir}/state.json` (version 4; v2 and v3 files are
migrated on open). State is saved atomically, but keep the backup for rollback.
Never copy a state file between a running and a new instance without stopping
both, and never run a manual `--once` while the service is running.

## 11. Uninstall

```sh
sudo systemctl disable --now jobs-collector.service
sudo rm /etc/systemd/system/jobs-collector.service
sudo systemctl daemon-reload
sudo rm /usr/local/bin/jobs-collector
sudo rm -r /etc/jobs-collector
# Back up first if you may reinstall; this deletes dedup state and spooled events
sudo rm -r /var/lib/jobs-collector
sudo userdel jobs-collector
```

## Troubleshooting

| Symptom | Cause / action |
| --- | --- |
| Exit `2` | No config found and no default discoverable, unexpected args, or `--full` without `--once` |
| Exit `1`, `config: ...` | Unknown/malformed field or bad env override; config is validated before any filesystem writes. `unknown field "inbox_dir"` means the pre-rename key was used; change it to `paths.spool_dir` |
| Exit `1`, `state: lock held` | Another instance is running, or a manual `--once` raced the service; stop the service or use its scheduled cycle |
| Exit `1`, `listen health.addr` | Port already bound; change `health.addr` or clear it |
| `nats_stream_failed` / `nats_publish_failed` | Startup stream setup or publish failed (JetStream disabled, permissions, or existing stream subject filter differs from `<delivery.nats.subject_prefix>.>`); recreate the stream or fix the config |
| Health `starting` for longer than expected | First full pass still running (large source, backfill pending, or slow detail requests); inspect `full_pass` logs |
| Health `stale` | No completed cycle within `2 * polling.fast_interval_seconds`; check service logs and outbound network access |
| Health `outbox_full` | Delivery sink unavailable or failing past retry window; check `hook_failed`/`nats_publish_failed` logs and sink |
| Health `nats_unavailable` | Broker unreachable, credentials rejected, or NATS publish failing; URLs are redacted in logs, verify `delivery.nats.url` / `delivery.nats.creds_file` and `nats_stream_failed` logs |
| No notifications | Notifications are best-effort and silent on success; check `notify_failed`/`notify_dropped` logs, `notifications.channels: []`, and the ntfy URL |
| `delivery_expired` | Event exceeded `delivery.max_age_seconds` (default 24 h) without sink success; delivery is deliberately dropped after the deadline |
| `delivery_sink_mismatch` | Pending records were created under a different delivery mode; expected after switching spool↔NATS, they are marked failed |
