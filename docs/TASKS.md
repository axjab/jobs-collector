# TASKS — jobs-collector

## i006 — Scotiabank adapter (completed)

- Add `internal/scotiabank` implementing `source.Provider` for the SuccessFactors
  jobs2web site: strict `base_url` options, bounded one-page search fast
  discovery, streaming RSS feed full reconciliation, and detail enrichment with
  listing fallbacks; preserve numeric native IDs and standard-library-only
  XML/HTML parsing.
- Register `type: "scotiabank"` in `internal/registry`; keep RBC construction
  and behavior unchanged.
- Extend `event.NormalizeTimestamp` for listing `Jan 2, 2006` and detail
  `Mon Jan 02 15:04:05 MST 2006`; add synthetic search/feed/detail fixtures.
- Add offline client/parser/provider/registry/event tests plus daemon
  integration proving one enriched `scotiabank:<numeric>` event and zero
  duplicate emissions across repeated full+fast cycles.
- Record RBC/Workday probe results and Scotiabank endpoint details in
  `docs/PROVIDER_NOTES.md`; update `SPEC.md`, `README.md`, `AGENTS.md` and
  `CHECKLIST.md`.

## i005 — Config environment overrides (completed)

- Add `JOBS_COLLECTOR_<UPPER_JSON_KEY>` overrides for every top-level config key,
  applied after JSON decoding and before defaults/validation.
- Support `_FILE` companions for secret-bearing values, strict parsing, trailing
  CR/LF trimming, empty-path rejection, and `VAR`/`VAR_FILE` conflict errors.
- Document environment precedence, list `null` clearing, `nats_creds_file`
  companion naming, and `notify-test` config loading in README/SPEC.
- Cover strings, integers, booleans, list fields, `_FILE` errors, and unknown
  variable handling with offline tests.

## i004 — Notification channels / ntfy (completed)

- Add configurable notification channel abstraction; implement only ntfy now,
  with explicit extension points for terminal, hook, webhook, SMTP and future
  channels.
- Default ntfy topic `https://ntfy.sh/jobs-alert`; `notifications[].url`
  overrides it; omitted `notifications` defaults to ntfy, explicit `[]` disables.
- Send posting changes and significant events (anomalies, expired/mismatched
  delivery, outbox full, NATS outage/recovery, unavailable event payload) with
  realistic ntfy headers/body; never include description text.
- Add bounded best-effort notification dispatcher, `notify_failed` /
  `notify_dropped` logs, and a `just notify-test` command that sends a real
  sample notification through production formatting and sender code.
- Support selecting every notification type in `just notify-test` via `--type`
  or `--list`, with offline tests capturing each realistic request.
- Digest anomalies per pass, suppress duplicate anomaly notifications for
  `notify_anomaly_cooldown_seconds` (default 3600), and exclude chronic
  `count_mismatch` notifications unless `notify_count_mismatch` is enabled.
- Update config example, docs, tests, and offline coverage.

## i003 — Event v3 and optional NATS delivery (completed)

- Normalize the event v3 contract: UTC RFC 3339 timestamps, structured plural
  `locations`, `work_mode`, `canonical_url`, `apply_url`, `extra`, explicit
  `detail_complete`, no `is_repost`, no single-string location.
- Emit one immutable event per posting after up to 3 detail attempts; retry
  detail before emission, then emit one final degraded event if needed.
- Replace summon terminology with explicit hook naming; make `hook_cmd`
  optional; keep local spool+hook as the default delivery mode.
- Add optional built-in NATS JetStream publisher using the official NATS Go
  client; single-node file storage, auto-created stream, publisher ack,
  credential-safe errors.
- Implement durable outbox delivery with at-least-once retries, 24-hour stale
  deadline, bounded backoff, bounded outbox (1000 events / 64 MiB), discovery
  pause on backpressure, and audit retention cleanup.
- Upgrade state to v3 with v2 migration preserving seen/meta and legacy pending
  records as hook deliveries.
- Extend health with degraded delivery/outbox status and update logs/error
  fields; update docs, example config, and tests.

## i002 — Multi-provider refactor (completed)

- Rename module/binary/commands to `jobscollector` / `jobs-collector`; preserve CLI
  flags and exit codes.
- Add `internal/source` identity (`PostingID`, `SplitID`), `HTTPSettings`, and
  the `Provider` adapter contract; add `internal/registry.Build` with one
  explicit type switch.
- Move RBC discovery/parsing into `rbc.Provider` (`Fast`, `Full`, `Posting`,
  `Enrich`) with strict `rbc.Options`; keep RBC helpers unexported in `rbc`.
- Generalize daemon loops/backfill/delivery/enrichment over sorted provider IDs;
  per-provider backfill metadata; generic emit and anomaly source scoping.
- Write v2 state (`discovery`, `posting_id`, `meta.providers`), reject v1 with
  `unsupported state version 1`, validate source-qualified IDs on load.
- Update event golden contract (`posting.id`, `source:"rbc"`), example config
  `/var/lib/jobs-collector`, docs, and tests including multi-source proof and
  malformed-config/v1 CLI checks.
- Add opt-in `/health` endpoint (`health_addr`, JSON lifecycle statuses, logs,
  tests) and keep the config/docs contract current.

## Roadmap (later)

- Installation on other hosts: follow the [installation playbook](INSTALL.md).

## i001 — Historical RBC-only draft (superseded)

The former T01–T06 list described `cmd/rbc-jobs-daemon`, global `base_url` and
`slices`, `req_id` event/state fields, and version 1 state. Those contracts are
superseded by i002 and i003; see `docs/SPEC.md` and `git history` for the
archive.
