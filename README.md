# jobs-collector

Watch configured job sources through small Go adapters, dedup postings by
source-qualified identity (`<source>:<external-id>`), perform bounded detail
enrichment, and emit one immutable JSON event per new posting. Delivery is
at-least-once with a configurable deadline: the default local spool with an
optional hook, or an optional NATS JetStream sink. The daemon itself is
provider-neutral. Contracts are authoritative in `docs/SPEC.md`; installation
steps are in `docs/INSTALL.md`.

## Features

- **Job sources:** RBC, Scotiabank, Workday sites (TD, BMO, CIBC, Desjardins)
  and Avature (National Bank).
- **Only new postings:** each posting is announced once, with its details
  fetched and its description converted to Markdown.
- **Filtering:** keep or drop postings by title, company, description, location,
  work mode or [distance from home](#distance-from-home). The filter file
  reloads without a restart.
- **Distance and remote:** every event says how far the job is (`distance_km`)
  and whether it looks remote (`remote`), anywhere in the world.
- **Delivery:** local JSON files with an optional hook, or NATS JetStream, with
  retries.
- **Notifications:** best-effort ntfy messages for new postings and problems.
- **Operations:** run in the foreground or background, check health with
  `doctor`, and try a single posting URL through the whole pipeline.

## Distance from home

Tell the daemon where you live, in the config file:

```yaml
home:
  lat: 45.4112      # your own coordinates
  lon: -75.6981
  country: CA       # two-letter country code
```

Then limit postings in the filter file:

```yaml
include:
  - { field: distance, within: 100 } # km
```

A job passes when it is within the limit, even across a state or national
border. A remote job with a location in your `country` counts as 0 km.

- A posting with several locations counts the closest one.
- `include` lines are alternatives: a posting matching any one of them passes.
- Distances are straight lines to the centre of the job's town, not to its
  street address.
- A job whose town can't be placed has `distance_km: null` and does not pass.
- The place lists are built in, so nothing is looked up online.

To see why a posting was kept or dropped, run it on its own:
`just run --fresh <posting-url>` (a posting that passes is really delivered and
notified). The log shows the comparison, such as
`100 < 3454.5 km`.

## Architecture

[![Animated preview of the jobs-collector data flow](docs/architecture.gif)](docs/daemon-architecture.html)

**[View the standalone HTML/SVG diagram](docs/daemon-architecture.html)** — open `docs/daemon-architecture.html` locally in a browser for the original SVG animations and the pause/play control.

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for the data-flow overview and boundaries.

## Delivery modes

Only one sink is active per run. The two modes differ in where events end up and
what counts as delivery:

| Behaviour | Local spool (`delivery.mode: "spool"`) | NATS (`delivery.mode: "nats"`) |
| --- | --- | --- |
| Event file | Written atomically to `paths.spool_dir`; never auto-deleted | Written as an audit copy; cleaned after the retention window |
| External delivery | Optional `delivery.hook.cmd` (disabled when empty) | Publishes to JetStream on `<delivery.nats.subject_prefix>.<source>` |
| Delivery acknowledgement | Local spool write accepted; or hook exit status when configured | JetStream publisher acknowledgement (`PubAck`) |
| Event retention | Permanent by default | `delivery.event_retention_seconds` (default 7 days) for terminal files |
| Retry management | Durable outbox (`pending_delivery` in `state.json`, not the spool) with bounded backoff until `delivery.max_age_seconds` (default 24h) | Same outbox and deadline |

The event file is written in both modes before delivery is acknowledged. In
NATS mode it is an audit copy, not the delivery sink.

In spool mode with `delivery.hook.cmd: []`, writing the event file is the
successful delivery (`event_spooled`); the file remains in the local spool for
any independent consumer to read. Spool consumers treat the directory as
read-only; see the spool consumer contract in `docs/SPEC.md`.

In both modes delivery tracking ends at the configured sink. The daemon never
receives downstream consumer acknowledgements: `delivered` means the spool was
written, the hook exited successfully, or JetStream acknowledged the publish —
not that downstream processing completed. This boundary is part of the design
contract.

## Commands

Run `just` or `just help` for the list. Recipes delegate to the Go toolchain and
the daemon binary; state and spool paths always come from the config file.

| Command | Purpose |
| --- | --- |
| `just help` | Show the recipe list |
| `just build` | Build `bin/jobs-collector` |
| `just test [pkgs...]` | Run Go tests (default all packages, offline) |
| `just check` | Verify justfile/docs interface, shell scripts, gofmt, build, vet and tests |
| `just run [config]` | Validate visibly, then run the daemon loop; with no args, open the interactive yes/no/help prompt |
| `just run once <config>` | Validate visibly, then run one cycle and exit (full pass first while backfill is pending) |
| `just run full <config>` | Validate visibly, then force one full pass and exit (`--once --full`) |
| `just run [--config <path>] [--source <id>] [--fresh] <posting-url>` | Run one targeted posting URL through the real online pipeline (live delivery/notifications for allowed targets; filtered targets suppress them; `--fresh` uses isolated temporary state/spool and re-emits even if seen) |
| `just run -d [--config <path>]` | Start the daemon in the background |
| `just doctor [config] [--json]` | Check the daemon, configuration, delivery, storage and network |
| `just stop [config]` | Stop the background daemon and wait for it |
| `just logs [config] [-f]` | Show or follow the background log |
| `just smoke` | Start, check and stop a background daemon against a local fake site, with notifications off |
| `just install` | Build, then install the binary and systemd unit (uses `sudo`; `DESTDIR=<dir>` stages without it); starts nothing |
| `just notify-test [config] [--url URL] [--type TYPE]` | Send one realistic notification of the selected type; `--list` shows all types |
| `just release` | Interactive wizard to publish a GitHub release via `gh` (tag, notes, pre-release, optional binary) |
| `just clean` | Remove `bin/` |

Run `bin/jobs-collector -h` for short usage or `bin/jobs-collector --help` for
the embedded man-style long help covering options, config load order,
environment overrides, and standalone filter-file syntax.

`bin/jobs-collector validate [--config <path>]` validates and prints the
resolved `Config` path/source, `Filter` path/mode, and `Status: valid`.
`bin/jobs-collector run [--config <path>] [--once] [--full]` validates silently
and runs; use it in scripts. Bare `bin/jobs-collector` on a terminal shows the
same summary and prompts with the verbatim options `yes`, `no`, `help`
(default `no`); on non-terminal input it prints usage and exits `2`.

`bin/jobs-collector run [--config <path>] [--source <id>] [--fresh] <posting-url>`
runs one targeted posting URL through the normal enrichment, filter, dedup,
event, delivery, and notification pipeline without running source discovery
(no `Fast`/`Full`, no backfill/last-pass metadata changes, no `/health`
listener). Allowed targets perform real local-spool (optional hook) or NATS
delivery and real configured notifications; intentionally filtered targets are
recorded as `filtered` with no event, hook, or posting notification. Normal
persistent dedup applies: an already-seen target is not re-evaluated, so use
fresh `paths.state_dir` and `paths.spool_dir` to test a changed filter, or pass
`--fresh` to run with isolated temporary state/spool subdirectories under the
configured paths (removed on exit): it bypasses seen dedup and the state lock,
re-emits under a new event ID, and leaves configured state, pending deliveries,
and spool files untouched, so it can run beside a running daemon. Every
newly processed target logs `filter_evaluation` with per-condition
index/field/matcher/matched results (and for `distance` the comparison made, such
as `600 < 14633 km`) and reason (`allowed`, `no_include_match`, or `excluded`),
never description text or filter tokens, plus `targeted_pass`
with discovery `"targeted"`.

### Background mode and health

```sh
bin/jobs-collector run -d        # start in the background; returns once it is up
bin/jobs-collector doctor        # what is healthy, and what to fix (--json for scripts)
bin/jobs-collector logs -f       # follow the background log
bin/jobs-collector stop          # shut down cleanly and wait; never force-kills
```

The background log is `{paths.state_dir}/jobs-collector.log`, rotated at 10 MiB
with one old file. `doctor` only looks: it connects to the job sites, NATS and
ntfy but scrapes, publishes and sends nothing, and exits `1` when something is
broken, including when the daemon is not running. `run -d` does not survive a
reboot; for that, install `svc/jobs-collector.service` (see
`docs/INSTALL.md`). All four accept `--config <path>`.

On an interactive terminal, daemon logs render inline as human-readable lines
with a UTC timestamp, aligned level, message, and sorted context fields;
`NO_COLOR` disables color styling. Empty or `dumb` `TERM` and renderer failure
fall back to plain human lines without terminal controls. Redirected or
non-TTY `stderr` remains the canonical JSON log stream byte-for-byte.

Formatting and vetting are folded into `just check`; apply formatting with
`go fmt ./...`.

## Quick start

```sh
just check
just build
cp etc/config.yaml config.yaml   # edit paths.state_dir/paths.spool_dir to writable paths
just run once config.yaml
```

On a terminal, plain `just run` opens the interactive configuration
confirmation; `just run <config>` prints validation results before starting the
daemon.

Without `--config`, the daemon searches for the first existing config file in
this order: `JOBS_COLLECTOR_CONFIG`, `./config.yaml` (or `.yml`/`.json`),
`${XDG_CONFIG_HOME:-$HOME/.config}/jobs-collector/config.yaml` (or `.yml`/`.json`),
and `/etc/jobs-collector/config.yaml` (or `.yml`/`.json`). Files are never merged.

Configuration files use `.yaml` or `.yml` as the canonical YAML format; `.json`
remains accepted for compatibility. The format is selected by a case-sensitive
filename suffix: only lowercase `.yaml`, `.yml`, and `.json` are accepted, and
any other suffix (including uppercase or none) is rejected.
`etc/config.yaml` uses the generic system paths
`/var/lib/jobs-collector` and `/var/lib/jobs-collector/spool`; for a non-root
local run, point `paths.state_dir` and `paths.spool_dir` at a writable
directory.
The daemon writes only inside those two directories. The default
`delivery.mode: "spool"` writes
atomic event files and optionally invokes `delivery.hook.cmd`;
`delivery.hook.cmd: []` disables the hook. Set `delivery.mode: "nats"` and the
`delivery.nats.*` fields to publish to a durable JetStream stream instead. Set
`health.addr` (for example `127.0.0.1:8080`) to enable the opt-in `GET /health`
heartbeat; leave it empty to disable it. Add more providers under `sources` with
registered adapter types; `type` selects the adapter (`rbc`, `scotiabank`,
`workday`, `avature`).
Scotiabank configuration is shown in `etc/config.yaml`; adapter contracts
are in `docs/SPEC.md`. Notifications default to `type:"ntfy"` at
`https://ntfy.sh/jobs-alert`; override `notifications.channels[].url` or set
`notifications.channels: []` to disable. Run `just notify-test` (optionally with
a config path, `--url`, and `--type`) to send a real sample notification through
the same formatter and HTTP sender used by the daemon. `--list` prints the
selectable types: `event_emitted`, `event_emitted-degraded`, `anomaly`,
`nats_unavailable`, `nats_connected`, `outbox_full`, `delivery_expired`,
`delivery_sink_mismatch`, and `event_file_missing`. Anomalies from one pass are
digested into one notification, duplicate anomaly notifications are suppressed
for one hour (`notifications.anomaly_cooldown_seconds`), and the recurring
`count_mismatch` warning is notification-silent unless
`notifications.count_mismatch` is set to `true`.

Optional posting filtering is configured under inline `filter` with `include`
and `exclude` condition lists using `field` plus `containing` for text fields or
`one_of` for `work_mode`, or `within` for `distance`; exclusions win over
includes. Alternatively set
`filter_file` to a standalone file containing the same mapping, for example
`./filter.yaml` or `./filter.yml`; it is loaded at startup and hot-reloaded at
each pass boundary (invalid or missing updates keep the previous filter and log
a warning). Relative paths resolve from the daemon working directory. `filter`
and `filter_file` are mutually exclusive.

When neither `filter`, `filter_file`, nor a filter environment override is set,
startup looks next to the main config file for `filter.yaml` and then
`filter.yml`. If found, that default file is discovered and hot-reloaded like an
explicit `filter_file`, and startup logs `filter_file_discovered` with the path;
if both exist, config load fails rather than choosing silently. Discovery happens
only at startup; create/edit the file during a run only if it was already
discovered or explicitly configured. `filter: {}` is an explicit empty filter
and disables default discovery while matching all postings. Both example keys
are commented out in `etc/config.yaml`; a generic standalone example is
at `etc/filter.yaml`. See `docs/SPEC.md` Posting filter.

Every leaf config key can be overridden with an environment variable named
`JOBS_COLLECTOR_` plus the upper-cased dotted JSON path (dots become
underscores): `paths.state_dir` → `JOBS_COLLECTOR_PATHS_STATE_DIR`,
`delivery.nats.url` → `JOBS_COLLECTOR_DELIVERY_NATS_URL`, `health.addr` →
`JOBS_COLLECTOR_HEALTH_ADDR`. `filter` is the sole exception: override the
inline mapping with `JOBS_COLLECTOR_FILTER` holding YAML (JSON is valid YAML), or
set `JOBS_COLLECTOR_FILTER_FILE` to the path of a hot-reloaded filter file;
these two are mutually exclusive and either overrides the config file's
`filter`/`filter_file`. Nested variables such as
`JOBS_COLLECTOR_FILTER_INCLUDE` are not supported. Environment values take
precedence over the config file and are validated on load; an empty value
disables `health.addr`. List fields (`delivery.hook.cmd`,
`notifications.alert_cmd`, `notifications.channels`, `sources`) still take JSON
arrays (or `null` to clear) regardless of the config file format, for example
`JOBS_COLLECTOR_DELIVERY_HOOK_CMD='["/usr/local/bin/notify"]'`. Legacy flat
variable names are ignored like other unrelated `JOBS_COLLECTOR_*` variables,
and `--config` remains optional when a default config file is discoverable.

For secrets, any of those variables can be supplied from a file instead by
setting its `_FILE` companion, such as
`JOBS_COLLECTOR_DELIVERY_NATS_URL_FILE`, or
`JOBS_COLLECTOR_NOTIFICATIONS_CHANNELS_FILE` holding a JSON array whose
notification URL stays out of the environment. The file content becomes the
value with trailing CR/LF removed. Setting both `VAR` and `VAR_FILE` is an
error, an empty `_FILE` path is rejected, and unreadable files fail config load
naming the `_FILE` variable. `JOBS_COLLECTOR_DELIVERY_NATS_CREDS_FILE` directly
overrides `delivery.nats.creds_file`; its file-backed companion is
`JOBS_COLLECTOR_DELIVERY_NATS_CREDS_FILE_FILE`. `JOBS_COLLECTOR_FILTER_FILE` is
the exception to the companion convention: it names the reloaded filter file
itself, not the content of `JOBS_COLLECTOR_FILTER`.
`just notify-test <config>` also loads through `config.Load`, so environment
overrides apply when testing with a config file.

## Development

Unit tests use `testdata/` fixtures and `httptest` only; they make zero live
network calls (including no live NATS, RBC or Scotiabank calls). Live acceptance
against a provider is explicit and never part of `just check` or unit tests.

Layout and rules live in `AGENTS.md`; the contract lives in `docs/SPEC.md` and
installation steps in `docs/INSTALL.md`.

Place and postal data © [GeoNames](https://www.geonames.org/), CC BY 4.0,
modified.

## Roadmap (later)

- Installation on other hosts: follow the [installation playbook](docs/INSTALL.md).
