# CHECKLIST — jobs-collector

- [x] `just check` (`go build ./...`, `go vet ./...`, `go test ./...`) passes
  with fixtures/httptest only (no live network in tests); `just build` produces
  `bin/jobs-collector`.
- [x] CLI `jobs-collector --config <path> [--once] [--full]` exits 0/1/2 with the
  pinned semantics; no-argument usage exits 2.
- [x] Human-readable TTY logs verified: interactive `stderr` renders inline
  human lines (`NO_COLOR` disables styling; empty/`dumb` `TERM` and renderer
  failure use plain lines without terminal controls) while non-TTY/redirected
  `stderr` preserves exact JSON records and exit codes.
- [x] Event v3 contract verified: fields, types, `source` provider ID,
  `posting.id` source-qualified, no `req_id`, `canonical_url`, `apply_url`,
  structured `locations`, `work_mode`, UTC RFC 3339 timestamps, `extra` object,
  `detail_complete`, no `is_repost`, compact single-line JSON + `\n`.
- [x] One immutable event per posting verified: up to 3 detail attempts then one
  final degraded event (`detail_complete:false`); no later enrichment rewrite;
  fallback fields null rather than empty strings or fabricated dates.
- [x] Identity and dedup verified: `PostingID`/`SplitID` round trips including
  native colons and empty-component rejection; emit-once across slices,
  widgets+sitemap, same native ID on two providers, and reruns; per-provider
  independent baseline seeding with `polling.backfill_emit: false`.
- [x] Adapter contract verified: provider options strictly decoded; unknown
  source type errors before state/inbox creation; `invalid_item` warns and skips;
  daemon enforces `posting.ID`; RBC `Enrich` rejects mismatched detail.
- [x] Sources verified: widgets size ≤ 100 with browser UA + headers, 429/5xx
  retries, 403 non-retry; sitemap index → all sitemap files; detail page
  `phApp.ddo.jobDetail.data.job`.
- [x] Anomalies verified: `count_mismatch`, `widgets_failed`,
  `widgets_page_cap`, `widgets_bad_response`, `sitemap_index_invalid`,
  `sitemap_fetch_failed` logged with `source` and sent to `notifications.alert_cmd` with
  `[<source-id>] ` message prefix.
- [x] Notifications verified: `notifications.channels` config defaults to ntfy at
  `https://ntfy.sh/jobs-alert`, allows URL override and explicit
  `notifications.channels: []` disable; unknown channel types/invalid URLs rejected; posting changes and
  significant events (anomaly, delivery_expired, sink mismatch, event file
  missing, outbox_full, NATS outage/recovery) produce realistic ntfy requests
  with Title/Priority/Tags/Click headers and no description text; anomalies are
  digested per pass, duplicate anomaly notifications are suppressed for
  `notifications.anomaly_cooldown_seconds` (default 3600), and `count_mismatch` is
  excluded unless `notifications.count_mismatch: true`; failures log `notify_failed`
  without changing event/delivery state; queue overflow logs `notify_dropped`;
  `just notify-test --url <local capture URL> --type <type>` sends a
  production-formatted sample of each selectable notification type (`--list`
  enumerates them).
- [x] Delivery verified: atomic `{event_id}.json` write, sha256, optional hook
  argv `<event_id> <abs path> <sha256>` with `hook_failed`/`hook_ok` logs and
  error fields; retry with same event_id; pending file reconstruction; delivery
  status transitions; expired events log `delivery_expired` and stop retrying.
- [x] NATS delivery verified with fake publisher in tests: JetStream publisher
  ack clears pending, subject `<prefix>.<source>`, `Nats-Msg-Id`/content-type
  headers, failure retains pending and logs error, recovery retries same event
  id, single-node file stream behavior documented, credentials redacted.
- [x] Outbox/backpressure verified: pending caps (`1000` events / `64 MiB`),
  outbox-full pauses discovery, retries continue, `outbox_full`/`outbox_resumed`
  logs, health reports degraded; NATS audit retention cleanup removes only
  terminal old files and preserves pending files; spool files are not
  auto-deleted.
- [x] State v3 verified: exact structures, non-nil maps, malformed posting IDs
  rejected, v2 migration preserves seen/meta and converts legacy pending records
  to `pending_delivery` with sink `hook`, v1/unknown versions rejected without
  rewrite.
- [x] Optional `/health` verified: empty `health.addr` disables it; valid TCP
  host:port syntax accepted and malformed values rejected; GET returns 503
  starting/stale/degraded and 200 ok with JSON headers, 404 unknown path, 405 +
  Allow GET for other methods, bind failure is fatal, lifecycle logs emitted,
  no sensitive content in responses.
- [x] Untrusted content treated as data; logs contain no description
  text/secrets; writes confined to `paths.state_dir` and `paths.inbox_dir`.
- [x] Malformed adapter config CLI check leaves no state/inbox dirs; v1 state CLI
  check exits 1 with unchanged bytes; operability audit passes.
- [x] Config environment overrides verified: `JOBS_COLLECTOR_<UPPER_PATH>`
  (dotted config path upper-cased with dots as underscores) applies after file
  decoding and before defaults/validation; strings, base-10 integers, booleans,
  JSON list values (including `null` clearing), and `_FILE` companions override
  file values; `filter` is the sole whole-map exception via
  `JOBS_COLLECTOR_FILTER`/`_FILE` (YAML, JSON valid) with no nested condition
  variables; empty `_FILE` paths, unreadable files, and `VAR`/`VAR_FILE`
  conflicts fail naming the variable; unknown and legacy flat variables are
  ignored; `--config` remains required; `just notify-test <config>` inherits
  overrides through `config.Load`.
- [x] YAML config loading verified: lowercase `.yaml`/`.yml` suffixes decode as
  strict YAML (single document, unique keys, string mapping keys) through the
  shared JSON schema with unknown-field rejection; `.json` remains supported;
  unsupported or uppercase suffixes are rejected by `config.Load`.
- [x] Docs (`SPEC.md`, `AGENTS.md`, `README.md`, `TASKS.md`) updated; example
  config targets `/home/forge/src/jobs-collector/tmp` and validates through
  `registry.Build`.
- [x] Scotiabank adapter verified: strict `base_url`; bounded one-page search
  fast discovery (`table#searchresults`, desktop/mobile duplicate suppression,
  `jobDate`/`jobLocation`, invalid rows counted, `search_failed`/`invalid_item`);
  streaming RSS feed full reconciliation (RSS 2.0/Google Base namespace,
  `guid`/`g:id` equality, 64 MiB decoded cap, `feed_failed`, partial items
  returned, no `count_mismatch`); fallback and enriched detail mapping (clean
  h1 and balanced nested description span, JobPosting metadata, same-host apply
  URL, listing fallbacks, HTML/base64 absent from description, no
  description/URL leak in errors); numeric `scotiabank:<id>` dedup across
  repeated full+fast cycles; explicit live acceptance outside unit tests
  recorded in `docs/PROVIDER_NOTES.md`.
