# jobs-ingress

Watch configured job sources through small Go adapters, dedup postings by
source-qualified identity (`<source>:<external-id>`), perform bounded detail
enrichment, and emit one immutable JSON event per new posting. Delivery is
at-least-once with a configurable deadline: the default local spool with an
optional hook, or an optional NATS JetStream sink. RBC is the first adapter; the
daemon itself is provider-neutral. Contracts are authoritative in
`docs/SPEC.md`.

## Architecture

[![Animated preview of the jobs-ingress architecture](docs/architecture.gif)](docs/daemon-architecture.html)

**[View the standalone HTML/SVG diagram](docs/daemon-architecture.html)** — open `docs/daemon-architecture.html` locally in a browser for the original SVG animations and the pause/play control.

## Commands

Run `just` or `just help` for the list. Recipes delegate to the Go toolchain and
the daemon binary; state and inbox paths always come from the config file.

| Command | Purpose |
| --- | --- |
| `just help` | Show the recipe list |
| `just build` | Build `bin/jobs-ingress` |
| `just test [pkgs...]` | Run Go tests (default all packages, offline) |
| `just check` | Verify justfile/docs interface, shell scripts, gofmt, build, vet and tests |
| `just run <config>` | Run the daemon loop in the foreground |
| `just run once <config>` | Run one cycle and exit (full pass first while backfill is pending) |
| `just run full <config>` | Force one full pass and exit (`--once --full`) |
| `just clean` | Remove `bin/` |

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
cp config.example.json config.json   # edit state_dir/inbox_dir to writable paths
just run once config.json
```

`config.example.json` targets `/var/lib/jobs-ingress`; for a non-root local run,
point `state_dir` and `inbox_dir` at a writable directory. The daemon writes
only inside those two directories. The default `delivery_mode: "spool"` writes
atomic event files and optionally invokes `hook_cmd`; `hook_cmd: []` disables
the hook. Set `delivery_mode: "nats"` and the `nats_*` fields to publish to a
durable JetStream stream instead. Set `health_addr` (for example
`127.0.0.1:8080`) to enable the opt-in `GET /health` heartbeat; leave it empty to
disable it. Add more providers under `sources` with registered adapter types
(`rbc` today).

## Development

Unit tests use `testdata/` fixtures and `httptest` only; they make zero live
network calls (including no live NATS or RBC calls). Live acceptance against a
provider is explicit and never part of `just check` or unit tests.

Layout and rules live in `AGENTS.md`; the contract lives in `docs/SPEC.md` and
iteration notes in `docs/`.
