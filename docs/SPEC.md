# SPEC — jobs-collector (iteration i003)

## Goal

`jobs-collector`: a provider-neutral Go daemon that watches configured job sources
through small Go adapters, dedups postings by source-qualified identity in a
persistent v4 state file, performs bounded detail enrichment, and emits one
immutable event per new posting. Delivery is at-least-once with a configurable
deadline to the default local spool with an optional hook, or to an optional NATS
JetStream stream. RBC is the first adapter, not the daemon's domain model.

## Requirements

- **R1 Sources.** Config selects one or more adapters as `{id, type, options}`.
  `type: "rbc"` uses RBC's `/widgets` live listing index plus
  `/sitemap_index.xml` reconciliation. Future providers implement the same Go
  `source.Provider` interface and one registry switch case. There is no
  declarative JSON/HTML/XML scraping DSL.
- **R2 Identity.** Every posting identity is source-qualified:
  `posting_id = sourceID + ":" + externalID`. Network requests use provider-native
  IDs. Renaming a configured source ID changes the identity prefix; existing
  entries are not reused under a new ID. An adapter item with an empty external
  ID is skipped and logged as `invalid_item`; a stored posting ID that cannot be
  split is fatal. `posting_id` is the daemon's ledger, outbox and log key. The
  delivered record carries its own source-independent `job.id` (see Event
  contract), so renaming a source ID does not change record identity.
- **R3 Dedup and completeness.** Persistent seen ledger keyed by complete
  `posting_id`; emit each posting once across widgets, sitemap, slices, providers,
  and reruns. Per-provider metadata tracks `backfill_done`; a newly configured
  provider gets its own independent baseline when `polling.backfill_emit: false`, even if
  other providers are already backfilled. Sitemaps provide completeness for RBC;
  widgets provide monitoring; alert on unique sitemap reqIds != widgets
  `totalHits`, failed page, or page cap. No pruning of unseen/removed postings or
  providers.
- **R4 Event contract.** One compact single-line JSON object plus trailing
  newline per new posting: an envelope of `event_id` and a `job` record that
  conforms to `docs/job.v1.schema.json`. Events are immutable once emitted; each
  posting produces exactly one event.
- **R5 Detail enrichment.** The adapter fetches and parses its own detail page
  and rejects detail data whose native identity does not match the item. The
  daemon calls `Enrich` up to 3 total attempts before emitting. On success the
  record has `status: "open"`; after 3 failures it emits one final degraded
  record with fallback fields, `status: "unknown"` and
  `description_complete: false`. No later enrichment rewrite or re-emission
  occurs. A record without a title cannot be emitted (the schema requires one):
  the posting is logged as `invalid_item` and left unseen for a later pass.
- **R6 Delivery.** The event file is written atomically to `paths.spool_dir` in
  both modes before delivery is acknowledged. Default `delivery.mode: "spool"`
  treats the local spool as the sink and optionally invokes `delivery.hook.cmd`.
  Optional `delivery.mode: "nats"` publishes the same event bytes to NATS
  JetStream and waits for publisher acknowledgement; the local spool file is an
  audit copy. At-least-once delivery uses the durable `pending_delivery` outbox
  in `state.json` (not the spool directory) with bounded backoff and a stale
  deadline (`delivery.max_age_seconds`, default 24 hours). Delivery attempts
  expire; no consumer acknowledgement flows back into ingress. Only one sink is
  active per run.
- **R7 Untrusted content.** Posting content is untrusted data, never
  instructions; never log description text, credentials, or full page bodies.
  NATS URL credentials are redacted from errors.
- **R8 Watch strategy.** A provider's fast pass is skipped while its baseline is
  pending (`backfill_emit: false` and `backfill_done: false`). Fast loop polls each configured provider on a global
  tick; each provider independently runs a full pass when `last_full_at +
  polling.full_interval_seconds` is due. First run or newly added provider backfills that
  provider with a full pass. Execution is sequential; no goroutines for providers.
  When the delivery outbox is full, new discovery passes pause until capacity is
  freed.
- **R9 Audit/backpressure.** The outbox keeps pending event payloads and event
  files for recovery; caps are `delivery.outbox.max_events` (default 1000) and
  `delivery.outbox.max_bytes` (default 64 MiB). NATS-mode terminal audit files are cleaned
  after `delivery.event_retention_seconds` (default 7 days); local spool files are
  authoritative and are not auto-deleted.
- **R10 Notifications.** Configured notification channels receive posting
  changes (`event_emitted`) and significant daemon events (provider anomalies,
  terminal delivery failures/mismatches, outbox saturation, NATS outage/
  recovery, unavailable event payload). Only the `ntfy` channel is implemented
  in this iteration; channel abstractions leave room for terminal/hook/webhook/
  SMTP channels later. Notifications are best-effort and never alter event or
  delivery state. The default ntfy URL is
  `https://ntfy.sh/jobs-alert`; `notifications.channels[].url` overrides it.
  Omitted `notifications.channels` (including an empty `notifications` object)
  enables the default ntfy channel; explicit `notifications.channels: []`
  disables notifications.

Out of scope: the event consumer/agent runner, acknowledgement/disposition files,
evaluation, tailoring, application automation, trackers, reports, profiles,
notification channels other than ntfy (terminal, hook, webhook, SMTP are future
`Channel` implementations), removal/closure events, state pruning, databases,
and provider-specific scraping languages.

## Constraints

- Single host, one OS user, Go 1.26.
- The daemon writes only inside configured `paths.state_dir` and `paths.spool_dir`.
- Config requires explicit paths; no daemon code introduces `/var/lib` defaults
  or reads `/var/lib/rbc-jobs`.
- Unit tests use fixtures, `httptest`, and fake publishers only; they make zero
  live network calls.
- RBC live `/widgets` needs a browser-like `User-Agent`; `selected_fields` city
  values are case-sensitive (`OTTAWA`, `GATINEAU`).

## CLI

```text
jobs-collector [--config <path>] [--once] [--full]
jobs-collector run [--config <path>] [--once] [--full]
jobs-collector run [--config <path>] [--source <id>] [--fresh] <posting-url>
jobs-collector [run] -d [--config <path>]
jobs-collector doctor [--json] [--config <path>]
jobs-collector stop [--config <path>]
jobs-collector logs [-f] [--config <path>]
jobs-collector validate [--config <path>]
jobs-collector -h | --help
```

- `validate` resolves and validates the config and filter without starting the
  daemon. On success it prints `Config: <path> (<source>)`,
  `Filter: <path>|inline|none`, and `Status: valid` to stdout and exits `0`.
  Invalid config exits `1`; no config found exits `2`.
- `run` validates silently and starts the daemon; successful startup prints no
  validation summary. Errors still print. Existing flag-only invocations
  (`jobs-collector --config <path> [--once] [--full]`) remain supported and
  behave like `run`.
- `run <posting-url>` requires exactly one full posting URL and processes only
  that URL through the live pipeline. `--source <id>` is optional and overrides
  source inference; when omitted, conversion tries every configured URL-capable
  provider without fetching, and the URL must match exactly one source.
  `--fresh` is optional and runs with isolated temporary state and spool
  subdirectories under the configured paths (removed on exit), bypassing the
  persistent seen check and state lock so it can run beside a running daemon;
  configured state, pending deliveries, and spool files are untouched. Extra
  operands, `--source`/`--fresh` without a posting URL, `--once`/`--full` with a
  posting URL, and `--source`/`--fresh` outside `run` exit `2` before config
  loading. Config and filter resolution match ordinary `run`, including
  environment overrides and startup default filter discovery. The selected or
  inferred provider must be configured and implement direct URL conversion; the
  URL is converted to its source-qualified posting ID
  (`<source>:<external-id>`) before state or spool paths are opened. Missing
  source, unsupported provider capability, zero matches, ambiguous matches,
  bare native IDs, and invalid URL errors exit `1` and leave runtime paths
  untouched. Only the target posting is added as a new discovery candidate:
  provider `Fast`/`Full` are never called, provider
  `backfill_done`/`last_fast_at`/`last_full_at` are not modified, and no
  `/health` listener is started. Due pending deliveries still run before exit.
  Dedup is the normal persistent v4 state ledger: an already-seen target is not
  enriched, re-evaluated, or re-emitted (logging `targeted_pass` with
  `already_seen:true`), and a filtered target remains seen so testing a changed
  filter requires fresh `paths.state_dir` and `paths.spool_dir`. With
  `--fresh`, the run uses isolated temporary state and spool subdirectories
  that are removed on exit: the target is always processed with a new event
  ID, configured state and spool files are untouched, and the configured state
  lock is not taken; delivery and notifications still use configured sinks,
  and a filtered result is still suppressed. An allowed targeted run performs
  live side effects (one immutable event, configured local-spool (optional
  hook) or NATS delivery, and configured notifications for real); an
  intentionally filtered targeted run records `delivery_status:"filtered"` and
  creates no event file, hook call, or posting notification. Every newly
  processed target logs `filter_evaluation` and `targeted_pass` as described
  under structured logs, with discovery `"targeted"`. Filtered, already-seen,
  outbox-blocked, and per-item or delivery failures exit `0`; invalid config,
  target selection or URL conversion, state, and lock errors exit `1`.
- Bare `jobs-collector` with no arguments on a terminal shows the same config
  and filter summary and prompts with the verbatim options `yes`, `no`, `help`
  (default `no`). `yes` runs the daemon, `no` exits `0`, and `help` prints the
  embedded long manual and exits `0`. On non-terminal input it never starts the
  interactive UI; it prints usage and exits `2`.

- Config path resolution is first existing wins, never merged:
  1. explicit `--config <path>`;
  2. `JOBS_COLLECTOR_CONFIG`;
  3. `./config.yaml`, `./config.yml`, `./config.json`;
  4. `${XDG_CONFIG_HOME:-$HOME/.config}/jobs-collector/config.yaml` (also
     `.yml`/`.json`; `$HOME/.config` is used when `XDG_CONFIG_HOME` is unset or
     empty);
  5. `/etc/jobs-collector/config.yaml` (also `.yml`/`.json`).
  An explicit `--config` or `JOBS_COLLECTOR_CONFIG` path is used as-is; a
  missing file is an error and does not fall back to default locations.
- `--full` only with `--once`; `--once` and `--full` are only valid with `run`
  (including legacy flag-only invocation), are rejected by `validate`, and
  cannot be combined with a targeted posting URL; `--source` and `--fresh`
  require a posting URL on `run` and are rejected otherwise; `-h` prints short
  usage and flags and `--help` prints the embedded man-style long help
  (including configuration load order, environment overrides, and standalone
  filter-file syntax); both exit 0.
- `--once` runs one cycle: for each source in sorted ID order, full pass when
  `--full` or provider `backfill_done == false`; then fast pass for each source;
  then due pending deliveries; then NATS audit cleanup; health success is marked
  if context is not canceled.
- Without `--once`: loop. On start full pass for providers with
  `backfill_done == false`; then fast passes, pending deliveries, audit cleanup,
  health success, sleep until next fast tick, then full pass for providers whose
  `last_full_at + polling.full_interval_seconds` is due. SIGTERM/SIGINT finish the current
  atomic step, save state, exit 0.
- Exit codes: 0 completed (anomalies/per-item failures/delivery failures do not
  change exit code; they are retried/expired per delivery contract); 1 fatal
  (invalid config/state, state/spool I/O error, lock held, health bind failure,
  NATS stream incompatibility); 2 usage error, including no config file found
  and no discoverable default; 130 interactive prompt aborted (Ctrl-C).
- Single instance: non-blocking `flock` on `{paths.state_dir}/lock` (retried
  briefly, since a status probe holds a shared lock for an instant). The holder
  records `{"pid","started_at","mode","health_addr","log_path"}` in the lock
  file, with `mode` `daemon`, `once` or `targeted`, and clears it on clean
  shutdown.
- `-d` starts the foreground daemon as a detached child in the same working
  directory and exits `0` only after its startup succeeded, `1` with the reason
  otherwise or when the lock is already held. It is rejected (exit `2`) with
  `--once`, `--full`, a posting URL or any other command. The child logs JSON
  lines to `{paths.state_dir}/jobs-collector.log`, renamed to `.log.1` at
  10 MiB.
- `stop` sends SIGTERM only to a `daemon`-mode holder verified to have the lock
  file open, then waits up to 30 s; it never sends SIGKILL. Exit `0` when
  stopped or not running, `1` otherwise.
- `logs` prints the last 100 lines of the background log; `-f` follows. Exit `1`
  when there is no log.
- `doctor` checks the daemon (process, `/health`, progress), configuration,
  delivery (state, outbox, hook, alert command), storage (access, free space)
  and network (NATS stream, source hosts, notification hosts; always checked).
  It creates, publishes and sends nothing and fetches no source page. `--json`
  prints `{"status","sections":[{"title","checks":[{"name","status","message",
  "advice"}]}]}` with status `info`, `ok`, `warn` or `fail`, and never includes
  notification topics or environment values. Exit `0` for `ok`/`warn`, `1` for
  `fail` (including not running, and no or invalid config), `2` usage, `130`
  interrupted.

## Config (YAML with JSON compatibility, `JOBS_COLLECTOR_*` env overrides, unknown fields rejected)

YAML is the canonical configuration format. `config.Load` selects the format
by a case-sensitive filename suffix: only lowercase `.yaml`, `.yml`, and
`.json` are accepted. `.yaml` and `.yml` decode as strict YAML (exactly one
document, unique mapping keys), `.json` remains accepted and decodes as strict
JSON, and any other suffix (including uppercase or none) is rejected with
`config: unsupported config file extension ...`. Both formats reject unknown
fields and trailing data and share the same schema and defaults.
When the config path is not supplied explicitly, startup resolves it in this
order: `JOBS_COLLECTOR_CONFIG`, then the current directory (`config.yaml`,
`config.yml`, `config.json`), then
`${XDG_CONFIG_HOME:-$HOME/.config}/jobs-collector/` (`config.yaml`, `config.yml`,
`config.json`), then `/etc/jobs-collector/` (`config.yaml`, `config.yml`,
`config.json`). The first existing file wins and files are never merged. An
explicit path (`--config` or `JOBS_COLLECTOR_CONFIG`) never falls back if missing.

```yaml
paths:
  state_dir: /var/lib/jobs-collector
  spool_dir: /var/lib/jobs-collector/spool
polling:
  fast_interval_seconds: 45
  full_interval_seconds: 3600
  backfill_emit: false
http:
  user_agent: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
  request_timeout_seconds: 20
  max_retries: 3
  detail_min_interval_ms: 1000
delivery:
  mode: spool
  max_age_seconds: 86400
  event_retention_seconds: 604800
  outbox:
    max_events: 1000
    max_bytes: 67108864
  hook:
    timeout_seconds: 60
    cmd: []
  nats:
    url: ""
    stream: JOBS
    subject_prefix: jobs.posting
    creds_file: ""
    publish_timeout_seconds: 5
notifications:
  alert_cmd: []
  anomaly_cooldown_seconds: 3600
  count_mismatch: false
  channels:
    - type: ntfy
      url: "https://ntfy.sh/jobs-alert"
      timeout_seconds: 10
health:
  addr: "127.0.0.1:8080"
filter:
  include:
    - { field: location, containing: [remote] }
    - { field: title,    containing: [analyst] }
  exclude:
    - { field: title,    containing: [manager] }
sources:
  - id: rbc
    type: rbc
    options:
      base_url: "https://jobs.rbc.com"
      slices:
        - name: city-example
          selected_fields:
            city: [CITY]
```

Defaults for omitted optional delivery fields: `delivery.mode: "spool"`,
`delivery.max_age_seconds: 86400`, `delivery.outbox.max_events: 1000`,
`delivery.outbox.max_bytes: 67108864`, `delivery.event_retention_seconds: 604800`,
`delivery.hook.timeout_seconds: 60`, `delivery.nats.stream: "JOBS"`,
`delivery.nats.subject_prefix: "jobs.posting"`,
`delivery.nats.publish_timeout_seconds: 5`,
`notifications.channels: [{"type":"ntfy"}]` (with URL defaulted to
`https://ntfy.sh/jobs-alert` and timeout 10),
`notifications.anomaly_cooldown_seconds: 3600`, and
`notifications.count_mismatch: false`.
`delivery.hook.cmd` is optional; if non-empty its argv[0] must be non-empty and a local
spool hook failure retries under the delivery deadline. `notifications.alert_cmd` remains
optional. `delivery.mode` must be `spool` or `nats`. In `nats` mode `delivery.nats.url`
is required and must be one or more `nats://`/`tls://` URLs with a host;
`delivery.hook.cmd` must be empty (one sink per run), and
`delivery.nats.stream`/`delivery.nats.subject_prefix` must be valid. Numeric limits
must be positive when configured. Strict unknown-field and trailing-data
rejection remains. `polling.backfill_emit` is one daemon-wide boolean applied
independently per source. `health.addr` is optional; empty disables `/health`.
`notifications.channels` entries
contain `type` (currently only `"ntfy"`), optional `url` (must be an absolute
`http://`/`https://` URL; empty defaults to the ntfy topic), and optional
`timeout_seconds` (default 10, must be positive). Omitted
`notifications.channels` (including an omitted or empty `notifications` object)
enables the default ntfy channel; an explicitly decoded
`notifications.channels: []` disables notifications.

`filter` is optional; omitting the `filter` key matches every posting and
preserves current behavior. Alternatively, `filter_file` is an optional path
to a standalone filter file containing the same mapping schema, for example
`./filter.yaml` or `./filter.yml`; relative paths resolve from the daemon
working directory. `filter` and `filter_file` are mutually exclusive.
`filter_file` is decoded strictly as YAML (`.json` paths decode as strict JSON;
JSON is valid YAML) and loaded at startup, then hot-reloaded at pass boundaries
as described in Posting filter.

If after decoding, environment overrides, and defaults neither `filter` nor
`filter_file` is set, `config.Load` checks the directory containing the main
config file for `filter.yaml` and then `filter.yml` at startup. If exactly one
exists, it becomes `filter_file` (marked discovered so the daemon logs
`filter_file_discovered` with the resolved path), is validated like any filter
file, and is hot-reloaded because its path is now set. If both exist, config load
fails with an error naming both paths rather than choosing silently. Discovery
only runs during `config.Load`; a default file created later is not picked up
until restart. Setting inline `filter` (including `filter: {}`) or any filter env
override suppresses discovery.
When present, inline `filter` is a strict mapping with an optional `include`
allowlist and an optional `exclude` denylist; absent, null, or empty `include`
allows every posting, and absent, null, or empty `exclude` means no exclusions.
An explicitly supplied empty filter (`filter: {}` or `filter: null`, including
an empty filter file) is valid, matches every posting, and logs `filter_empty`
at warn at startup or reload. Each condition is a mapping with `field` plus
exactly one matcher:

- Text fields `title`, `company`, `description_text`, and `location` require
  `containing`: a non-empty list of non-empty substring tokens (tokens that
  are empty or whitespace-only are rejected; accepted tokens keep their exact
  bytes and are lowercased for matching).
- `work_mode` requires `one_of`: a non-empty list of exact lowercase
  `onsite`, `hybrid`, or `remote` values.
- `distance` requires only `within`, a whole number of kilometres of at least 1,
  and needs the top-level `home` mapping: `lat` and `lon` in decimal degrees and
  `country`, an ISO 3166-1 alpha-2 code, are required; `region`, a province or
  state code accepted for `CA` and `US` only, is optional. Each key has an
  override such as `JOBS_COLLECTOR_HOME_LAT`.

Unknown keys, unknown fields, both or neither matcher for a condition, empty
token lists, and unsupported `work_mode` values are rejected with errors naming
`filter` (`config: filter...`, `config: filter.include[i]...`, or
`config: filter.exclude[i]...`). With no `include` conditions every posting is
allowed before `exclude` is checked; otherwise at least one `include` condition
must match and no `exclude` condition may match (deny wins over allow;
conditions within each list are ORed).

After file decoding and before defaults and validation, `config.Load` applies
environment overrides for any leaf config key whose variable
`JOBS_COLLECTOR_<UPPER_PATH>` is present, where `<UPPER_PATH>` is the dotted
YAML/JSON path joined with underscores and upper-cased (group objects such as
`paths` or `delivery` cannot be overridden as a whole; `filter`/`filter_file`
are the sole exception: `JOBS_COLLECTOR_FILTER` holds the complete inline filter
mapping as YAML (JSON accepted because JSON is valid YAML, decoded with the same
strict schema and validated identically), while `JOBS_COLLECTOR_FILTER_FILE`
holds the path to the standalone hot-reloaded filter file. Those two variables
are mutually exclusive, and either overrides the config file's
`filter`/`filter_file`. There are no nested filter condition variables such as
`JOBS_COLLECTOR_FILTER_INCLUDE`). For example
`paths.state_dir` → `JOBS_COLLECTOR_PATHS_STATE_DIR`, `delivery.nats.url` →
`JOBS_COLLECTOR_DELIVERY_NATS_URL`, `health.addr` →
`JOBS_COLLECTOR_HEALTH_ADDR`. Strings are taken verbatim (an empty
`JOBS_COLLECTOR_HEALTH_ADDR` disables `/health`); integers must be base-10;
booleans use Go `strconv.ParseBool` syntax; list fields (`delivery.hook.cmd`,
`notifications.alert_cmd`, `notifications.channels`, `sources`) accept JSON
arrays, and JSON `null` clears the list (same as in the config file).
Environment values take precedence over the config file; defaults and all
validation rules apply unchanged. Values that break a config rule fail with
that rule's usual config-key message, while unparseable environment values,
unreadable `_FILE` paths and `VAR`/`VAR_FILE` conflicts fail config load naming
the variable. Legacy flat variable names are simply ignored like other unknown
`JOBS_COLLECTOR_*` variables. The config file is still required.

Each `JOBS_COLLECTOR_<UPPER_PATH>` value may instead be supplied from a file
whose path is in `JOBS_COLLECTOR_<UPPER_PATH>_FILE` (for example
`JOBS_COLLECTOR_DELIVERY_NATS_URL_FILE`, or
`JOBS_COLLECTOR_NOTIFICATIONS_CHANNELS_FILE` holding the JSON array containing a
secret notification URL). File contents are used as the value with trailing
CR/LF bytes removed; an empty `_FILE` path is rejected and read failures fail
config load naming the `_FILE` variable. Setting both the direct variable and
its `_FILE` companion is an error. Note that
`JOBS_COLLECTOR_DELIVERY_NATS_CREDS_FILE` directly overrides
`delivery.nats.creds_file`, so its file-backed companion is
`JOBS_COLLECTOR_DELIVERY_NATS_CREDS_FILE_FILE`. `JOBS_COLLECTOR_FILTER_FILE` is
the exception to the companion convention: it names the hot-reloaded filter file
path itself rather than the content of `JOBS_COLLECTOR_FILTER`.

## Source configuration and adapter contract

```go
type Item struct {
    ID         string
    ExternalID string
    URL        string
    Title      string
    Location   string
    PostedAt   string
}

type Provider interface {
    Fast(context.Context) Result
    Full(context.Context) Result
    Posting(Item) event.Job
    Enrich(context.Context, Item) (event.Job, error)
}
```

`Result` carries `Items`, `Complete`, `Discovery`, scalar `Stats`, and
`Anomalies{Kind, Message, Fields}`. The daemon assigns `Item.ID` from source ID
and external ID, skips empty external IDs, dedups within a pass, sorts items by
posting ID, and sets `job.source.posting_id` to the item's external ID.
`Posting` is the fallback record; `Enrich` returns the enriched record or an
error. Adapters fill source facts; the daemon sets `status`,
`description_complete` and `observed_at`, then `event.Seal` derives `id` and
`content_hash`.

### RBC adapter

- **Fast:** per slice paginate `/widgets` from 0 with size 100; stop when
  `from + len(jobs) >= totalHits`, page returns 0 jobs, or after 20 pages.
  Missing/zero `refineSearch.status != 200` or absent `data.jobs` →
  `widgets_bad_response`; transport/HTTP failure after retries →
  `widgets_failed`; page cap or empty page while `from < totalHits` →
  `widgets_page_cap`. Collect unique reqIds across slices; unseen reqIds are new
  (sorted ascending, discovery `"widgets"`).
- **Full:** `SitemapIndex` → all sitemap files; keep job URLs on the configured
  base; any fetch/parse failure → `sitemap_fetch_failed` (or
  `sitemap_index_invalid`) and pass incomplete. Dedup reqIds; probe `TotalHits`;
  if OK and total differs → `count_mismatch`. If `!backfill_done` and
  `polling.backfill_emit=false`, seed unseen reqIds as baseline (`discovery:"sitemap"`,
  empty event ID/detected, `detail_complete:true`,
  `delivery_status:"delivered"`); with `polling.backfill_emit=true` emit them. On complete
  pass advance `backfill_done`/`last_full_at`; update `last_seen_at` for seen
  reqIds. Unseen reqIds emit sorted ascending with discovery `"sitemap"`.
- **RBC mapping:** `source.provider:"phenom"`, `source.board` is the
  `base_url` host, `posting_id` and `requisition_id` are the reqId. `url` is the
  detail page's `rel=canonical` without query or fragment when it is on the
  configured host and names the same reqId, else the constructed job URL.
  `apply_url` is the detail `applyUrl` (http/https) or null. `company` is
  `{RBC, rbc.com}`; `title` detail or slug fallback. `locations` come from
  `multi_location` (text, address, city, postal code, country) with region codes
  from the parallel `standardised_multi_location`; without it, display text is
  split on semicolons/newlines and a three-part `City, Region, Country`
  populates city, region and country. `employment` maps `type` (schedule),
  `jobType`/`workerSubType` (term, intern, contractor), `workerTypeDes`
  (employee) and `workHours`. `posted_on` is the source calendar day.
  `closes_on` is the `postingEndDate` day, minus one when the description says
  applications close at 11:59 PM the day before the deadline. `work_mode`,
  `language`, `department` and `pay` are null or empty. `Enrich` rejects
  mismatched detail reqId.
- **RBC posting URLs:** `run <posting-url>` accepts
  `{base_url}/ca/en/job/<reqId or jobSeqNo>/<slug>` without query or fragment.
  The item URL is the reqId form, which is what detail enrichment fetches.
- Anomaly kinds: `count_mismatch`, `widgets_failed`, `widgets_page_cap`,
  `widgets_bad_response`, `sitemap_index_invalid`, `sitemap_fetch_failed`.

### Scotiabank adapter

`type: "scotiabank"` adapts the SuccessFactors jobs2web site at
`https://jobs.scotiabank.com` (configurable `base_url`). `options` is strictly
decoded (`base_url` only; unknown fields and trailing JSON rejected).
`base_url` must be an absolute `http`/`https` URL with a host and no trailing
slash, user info, query, or fragment; invalid options or URLs create no files
or directories. Native posting IDs are the numeric trailing path segment of
`/<numeric-id>/` (trailing slash optional); the daemon assigns
`<source.id>:<numeric-id>`.

- **HTTP:** every request uses `http.user_agent`; search/detail send
  `Accept: text/html,application/xhtml+xml`, feed sends
  `Accept: application/rss+xml,application/xml;q=0.9,text/xml;q=0.8`.
  Decoded body caps are 2 MiB for search and detail and 64 MiB for the
  streaming RSS feed (gzip is decoded by the transport before the cap). Retries
  follow `http.max_retries` with retryable 429/5xx, non-retryable 403/other non-200,
  `Retry-After` seconds capped at 120s, and exponential 2s,4s,8s,16s... capped
  at 30s. Detail GETs are globally serialized with `http.detail_min_interval_ms`
  between request starts. Context cancellation interrupts requests, backoff and
  throttling and yields an incomplete pass without a new failure anomaly.
  Errors contain only operation/URL/status or XML/HTML structure diagnostics;
  cookies, response headers, bodies and descriptions are never logged or
  echoed. Response bodies are always closed.
- **Identity and timestamps:** job URLs resolve relative links, must use the
  configured base scheme/host, and reject query/fragment/userinfo; the
  returned canonical URL preserves percent-escaped path bytes. Listing
  `Dec 30, 2026` and detail `Thu Dec 03 02:00:00 UTC 2026` normalize to UTC
  RFC 3339; missing/invalid dates remain null. Locations retain the trimmed
  raw display label (including comma-separated postal codes) and populate city,
  region, and country from the first three comma-separated parts when present,
  preserving source abbreviations and nulling absent subfields. Remote mode is
  never inferred and unknown locations are not expanded.
- **Fast:** GET
  `{base_url}/search/?q=&sortColumn=referencedate&sortDirection=desc&startrow=0`.
  Require the `table#searchresults` marker (HTML challenge/error pages are not
  empty inventories). Parse each row containing `a.jobTitle-link`: use the
  first title link per row (desktop/mobile duplicates in a row do not duplicate
  jobs), `span.jobDate` under `td.colDate.hidden-phone`, and `span.jobLocation`
  under `td.colLocation.hidden-phone` (distance text is never a date). Invalid
  same-origin/URL/ID rows are skipped and counted. Dedup/sort by numeric ID
  string. Result: discovery `"search"`, `complete:true` only after a valid
  table/request, stats `{pages:1, jobs:N, invalid_items:M}`. Transport/table
  failure returns no jobs, `complete:false`,
  `search_failed` with message `Scotiabank search discovery failed` and
  `{error}`. Invalid rows retain valid rows and emit one `invalid_item` anomaly
  with message `Scotiabank search skipped invalid items` and `{count}`. Fast
  updates only `last_fast_at`.
- **Full:** GET `{base_url}/sitemap_index.xml`, which is an RSS 2.0 feed (Google
  Base namespace), not sitemap XML. Parse `channel/item` incrementally with an
  `xml.Decoder` over a 64 MiB decoded counting reader; never buffer the full
  feed and discard `<description>`. Require RSS root/channel structure. Each
  item requires `<link>` with a canonical numeric job URL; `<title>` is the raw
  source display title; `<location>` or namespaced `g:location` supplies the
  display location when present; `pubDate` is used only when present (observed
  feed items have none). When present, `<guid>` and `g:id` must equal the
  trailing link ID or the item is counted invalid. Dedup/sort by numeric ID
  string. Result: discovery `"feed"`, stats `{jobs:N, invalid_items:M}`,
  `complete:true` after a valid RSS/channel read even with zero jobs. Missing
  structure, malformed/truncated XML, HTTP failure, or body-cap breach yields
  `complete:false` and one `feed_failed` anomaly with message
  `Scotiabank RSS discovery failed` and `{error}`; successfully read prior
  items may be returned, but incomplete passes do not advance
  `backfill_done`/`last_full_at`. Successfully parsed invalid items aggregate
  into one `invalid_item` anomaly with message
  `Scotiabank feed skipped invalid items` and `{count}`. There is no
  cross-endpoint `count_mismatch`.
- **Enrich and fallback mapping:** `Enrich` first validates `item.url` with
  `canonicalJobURL`, requires the exact canonical absolute URL and matching
  numeric `ExternalID`, then fetches only that same-origin URL with the global
  detail throttle. Required detail `<h1>` (missing h1 is an error): the title
  comes from the heading's `itemprop="title"` node when present, otherwise from
  the heading after dropping `joblayouttoken-label` label spans and any leading
  `Title:` label; tags/entities are cleaned. Balanced
  `span[itemprop=description]` region (nested spans handled; missing region is
  an error; present-but-empty is allowed as null). JobPosting `<meta itemprop>`
  fields supply addressLocality/addressRegion/addressCountry, postalCode,
  datePosted, hiringOrganization, and optional validThrough; missing/invalid
  metadata is nonfatal. Mapping: `source.provider:"successfactors"`,
  `source.board` is the `base_url` host, `source.url` is `item.url`. A
  same-origin `<link rel="canonical">` with a matching numeric posting ID
  supplies `url` (clean slug even when `item.url` carries percent-encoding);
  missing, invalid, cross-host, or mismatched-ID values fall back to `item.url`.
  `requisition_id` comes from the description `Requisition ID:` text or
  `internalId`. `apply_url` is
  `https://<sapsf-host>/careers?company=<id>&career_ns=job_application&career_job_req_id=<req>`
  when the page exposes SuccessFactors `ssoUrl`/`ssoCompanyId` and a
  requisition ID, else null (the page's Apply anchor redirects to the homepage
  without a session). `title` detail title else listing title; `company`
  hiringOrganization else `"Scotiabank"`, domain `scotiabank.com`;
  `employment.hours_per_week` from "N hours/week" in the title. The location
  text is the description's `Location(s):` line, else the joined metadata, else
  the listing label; structured subfields come from metadata. Detail values are
  preferred over listing values so the same posting hashes the same however it
  was discovered. `posted_on` is the datePosted day else the listing day,
  `closes_on` validThrough only, `description` Markdown from the description
  region only (no scripts, styles or embedded images). `Posting(item)` fallback
  has `url=item.url`, listing title, location and date, and null
  requisition/apply/closes/description.
- Anomaly kinds: `search_failed`, `feed_failed`, `invalid_item`.

### Workday adapter

`type: "workday"` reads one site of a Workday tenant. `options` is strictly
`{base_url, company, domain}`: `base_url` is `https://<tenant host>/<site>` and
`company` is required. The tenant is the first host label. Requests go to
`/wday/cxs/<tenant>/<site>`, the JSON endpoints the site's own search page calls.

- **HTTP:** `internal/fetch` keeps the site's cookies (without them most
  requests get a Cloudflare challenge), starts requests at least
  `http.detail_min_interval_ms` apart and retries 429/5xx up to
  `http.max_retries` times, honoring `Retry-After`. Challenges are never solved.
- **Fast:** `POST .../jobs` offset 0 (20 newest postings), discovery `"search"`.
- **Full:** every page up to the first page's `total`, at most 2000 results
  (`result_cap`); discovery `"listing"`. A failed page yields `listing_failed`
  and an incomplete pass; the next full pass resumes at that page (in memory, so
  a restart begins again). Fewer unique postings than `total` is
  `count_mismatch`.
- **Identity:** the posting id is the requisition suffix of the job path
  (`R_1513765`, `R260008914-1`).
- **Mapping:** `source.provider:"workday"`, `board:"<tenant>/<site>"`, `url` the
  detail `externalUrl`, `apply_url` `<url>/apply` when `canApply`,
  `requisition_id` `jobReqId`, locations from `location` and
  `additionalLocations`, `work_mode` from `remoteType` when it says hybrid,
  remote/telework or on-site, schedule from `timeType`, hours from an "Hours:"
  line, `posted_on` `startDate`, `closes_on` the stated "Application Deadline"
  else the day before `endDate`. Pay is not parsed.
- **Posting URLs:** `run` accepts the public job URL with or without a locale
  segment.

### Avature adapter

`type: "avature"` reads an Avature portal; options as for Workday, with
`base_url` `https://<host>/en_XX/<portal>` because job pages are parsed by their
English labels.

- **Fast/Full:** `GET {base_url}/SearchJobs/?jobOffset=N`, 20 rows per page,
  newest first; Full continues until a page adds nothing (100-page cap). The
  portal's RSS feed does not page and its sitemaps are empty.
- **Mapping:** `source.provider:"avature"`, `board:"<host>/<portal>"`, posting
  and requisition id the "Job number" (must match the URL), `url` the canonical
  link, `apply_url` the portal's `Login?...jobId=` link, one location from
  "Location(s)" with province and country from the map query, plus work mode,
  schedule, term and "Posting date" from the labelled fields.
- **Posting URLs:** `run` accepts the job URL in any locale of the portal.

## Event contract

Wire format is compact single-line JSON without HTML escaping, ending with one
newline:

```json
{ "event_id": "06c407b1-248a-4b34-a01d-81f14f465e3f", "job": { "schema_version": 1 }, "remote": null, "distance_km": 91.2 }
```

`remote` and `distance_km` are derived by the daemon, so they sit beside `job`:

- `remote` is `"confirmed"` when `job.work_mode` is `remote`, else `"possible"`
  when the title, a location text or the description mentions remote work, else
  `null`.
- `distance_km` is the straight-line distance from `home`, rounded to 0.1 km.
  A posting is local when it is remote with a location in `home.country`, or
  located in `home.region` (anywhere in `home.country` without one). A local
  remote posting is at 0; otherwise the distance is to the nearest local
  location or, without one, to the nearest location anywhere. It is `null`
  without `home` or when no location can be placed.
- Places come from embedded GeoNames lists: Canadian towns and postal prefixes,
  and places of more than 500 people elsewhere. A location needs a country, as
  a code, a region, or a country, province or state name its text ends with.

`job` is defined by `docs/job.v1.schema.json`, a pinned copy (examples removed)
of the shared job model. The schema is authoritative for fields and types. Two
of its patterns use lookahead, which Go's `regexp` package cannot compile.

- Every key is always present; `null` or `[]` means the source did not state it.
- `job.id` is `provider:board:posting_id` with `%`, `:` and whitespace
  percent-encoded inside each part.
- `url` is the canonical public address; `source.url` is the address fetched.
- `posted_on`/`closes_on` are calendar days as the source wrote them;
  `closes_on` is the last day an application is accepted. `observed_at` is the
  UTC instant the record was built.
- `content_hash` is `sha256:` plus the digest of the RFC 8785 canonical JSON of
  the record without `content_hash`, `observed_at`, `source.url` and `extra`.
- Events queued in the outbox by an older release are delivered byte for byte in
  their old shape (`posting`), so consumers see both during an upgrade.

## Posting filter

One daemon-level `filter` decides whether each newly discovered posting becomes
an event, uniformly across every source and both Fast and Full passes. A
standalone filter is either configured explicitly via `filter_file`, or found
at startup as `filter.yaml`/`filter.yml` next to the main config file when no
filter setting is supplied; a discovered file logs `filter_file_discovered` at
info with its resolved `path` and otherwise behaves exactly like an explicit
`filter_file`. It is evaluated on the final `event.Job` candidate after the existing
enrichment attempts: the enriched record on success, or the provider
`Posting(item)` fallback when enrichment fails (with `status:"unknown"`).
Filtering never pre-filters `source.Item`, so detail enrichment still runs for
unseen postings that will be filtered out. An omitted or explicitly empty
filter matches every posting; an explicitly empty filter also logs
`filter_empty` at warn at startup or reload.

When a standalone `filter_file` is configured or discovered instead of inline
`filter`, the mapping file is loaded and strictly validated at startup like a config field.
At the start of every per-source Full and Fast pass (a pass boundary), the
daemon stats the file and checks inode identity (`os.SameFile`), mode, size,
and modification time; a changed file is re-read, strictly decoded and
validated, and its compiled matcher is swapped atomically. Atomic file replacement
(rename) is therefore picked up on the next pass boundary; no watcher dependency
or per-posting file access exists. A valid changed file logs `filter_reloaded` at
info with message `new posting filter detected and loaded`, and an explicitly
empty reload also logs `filter_empty` at warn. A missing,
unreadable, malformed, or invalid update keeps the previous matcher, logs
`filter_reload_failed` at warn with sanitized `error` text that never includes
filter tokens, and retries on later passes; identical repeated failures are
logged once until the failure state changes or a reload succeeds. Hot reload has
the same ledger semantics as any filter edit: it only affects newly discovered
unseen postings; already-seen delivered or filtered entries are never replayed
or re-evaluated. Reload happens at pass boundaries, so an in-flight pass
continues under the prior matcher snapshot.

Evaluation order is include matching followed by exclusion checking:

- When `include` has conditions, at least one must match or the posting is
  filtered out even when no exclusion matches; with no `include` conditions
  every posting is allowed.
- Conditions within each list are ORed. Exclusion checks apply after include
  matching; any matching `exclude` condition wins over an allow match (deny wins
  over allow).
- Text matching (`containing`) is Unicode case-insensitive substring via
  `strings.ToLower` only: no regex, no glob, no accent folding, and accepted
  tokens are not trimmed. `title` tests `job.title`, `company` tests
  `job.company.name`, and `description_text` tests the Markdown
  `job.description`; null never matches.
- `location` inspects every location and each non-null `text`, `address`, `city`,
  `region`, `postal_code` and `country` subfield independently with the same
  substring rule; nil or empty locations never match. `region` and `country` are
  ISO codes; full names match only where `text` carries them.
- `work_mode` compares the exact enum text against `one_of`; null never matches
  either an include or an exclude condition. Work mode is never inferred from
  description or location. RBC emits `work_mode:null`, so a `work_mode: remote`
  condition neither allows nor excludes RBC postings; catching RBC remote
  wording requires an explicit `description_text` filter, which is noisy because
  it matches untrusted body text.
- `distance` matches when `distance_km` is at most `within` and the posting is
  local (see Event contract). Any other posting never matches, however short its
  distance.
- Exclusions over broad text are durable: excluding title `manager` suppresses
  `Manager & Analyst`, and excluding description `remote` suppresses wording
  such as "this is not remote".

A non-matching or excluded posting creates no event UUID, `pending_delivery`
record, spool/NATS delivery, hook call, or notification. It is saved once as
`seen` with `delivery_status:"filtered"`, empty `event_id`/`detected_at`,
`detail_complete` from enrichment, and the observed discovery, and logs
`event_filtered` at info with only `posting_id`, `source`, and `discovery`.
Later passes skip it like any other seen entry (Full may update `last_seen_at`),
so it is never re-enriched. Changing the filter configuration (including a hot
reload) does not replay already-seen postings, filtered or otherwise. Baseline seeding
(`polling.backfill_emit:false`) is unchanged: it never enriches, evaluates the
filter, or emits. An allowed, non-excluded posting keeps today's event bytes,
state, notification, and delivery behavior unchanged.

For each unseen item in an emitting pass the order is `enrich -> allow/deny
filter -> capacity gate for an allowed non-excluded item`. Filtered postings do
not consume outbox capacity: a filtered item is recorded before any outbox-full
break, while the first allowed posting blocked by a full outbox remains unseen
and interrupts the pass so a later pass can retry it. Pass-start outbox pause
behavior is unaffected.

## Delivery

### Modes and hook

In both modes the immutable event file is written atomically to
`paths.spool_dir/<event_id>.json` before delivery is acknowledged. In NATS mode
it is an audit copy, not the delivery sink.

`delivery.mode:"spool"` (default) treats the local spool as the sink and, if
`delivery.hook.cmd` is non-empty, executes the hook with appended positional args
`<event_id> <abs event path> <sha256>`, working directory `paths.state_dir`, env
inherited, timeout `delivery.hook.timeout_seconds`, killing the process group on
timeout/context cancel. Empty `delivery.hook.cmd` is valid: the local spool
write is the delivery and the pending record clears on success.
`delivery.mode:"nats"` publishes the exact event bytes to NATS; the hook is not
invoked in this mode. Only one sink is active.

Logs use explicit hook terminology: `hook_ok` / `hook_failed`; failures include
error detail (captured stderr capped at 512 bytes) and retry under the delivery
deadline. `event_spooled` means local-spool delivery was accepted with no hook
configured; it is not the physical file-write log in hook or NATS modes.
Pending records whose stored sink does not match the configured delivery mode
are not delivered; they are marked `failed` with a `delivery_sink_mismatch`
error. Stored sink values are `spool` or `nats`; v3 pending records with sink
`hook` migrate to `spool`.

### NATS JetStream

- Official `github.com/nats-io/nats.go` client; connection is attempted at
  startup and lazily at publish. Initial NATS unavailability is non-fatal:
  `nats_unavailable` is logged at error with error detail, health is degraded,
  and pending deliveries accumulate until outbox caps with retry/backoff.
- Configured stream is ensured after a successful startup connect, best-effort:
  success logs `nats_stream_ready` at info with `stream`; failure logs
  `nats_stream_failed` at error, stays non-fatal, and leaves ensure
  to publish; it is ensured again on publish. If missing, create with file
  storage, replica 1, subjects `<delivery.nats.subject_prefix>.>`; if existing, require
  that exact subject filter and refuse to mutate an incompatible stream.
- Publish subject `<delivery.nats.subject_prefix>.<source>`, payload exact event JSON,
  header `Content-Type: application/json`, `Nats-Msg-Id: <event_id>`, and wait
  for JetStream publisher acknowledgement (`PubAck`, confirming stream storage)
  with `delivery.nats.publish_timeout_seconds`. `Nats-Msg-Id` suppresses
  publisher retries only within the stream's duplicate-tracking window (NATS
  default: 2 minutes for the daemon-created stream); consumers still must dedup
  by `event_id` and must not treat `PubAck` as downstream processing.
- Credentials from `delivery.nats.url` are redacted from error text; `delivery.nats.creds_file` may
  provide NATS user credentials.
- Single-node JetStream file storage is the chosen durability boundary: accepted
  messages survive a NATS process restart; host/disk loss of the broker is
  outside the first implementation and accepted. No consumer acknowledgement is
  fed back into ingress.

### Outbox and deadlines

- At event creation, state stores `seen` (event metadata, `detail_complete`,
  `delivery_status:"pending"`) and `pending_delivery` with sink, path, sha256,
  attempts, `next_try_at`, `expires_at` (`detected_at + delivery.max_age_seconds`,
  default 24h), and exact event bytes. State saves before the event file write.
- Immediate first attempt; on failure increment attempts and retry after
  `min(30s * 2^(attempts-1), 30m)`. On retry, the event file is verified and
  rewritten from stored payload if missing/mismatched.
- When `now >= expires_at`, stop retrying, remove pending, set
  `delivery_status:"expired"`, save, retain the event file per retention, and log
  `delivery_expired` at error level with `event_id`, `posting_id`, `source`,
  `sink`, `attempts`, `expires_at`, and error.
- Success removes pending, sets `delivery_status:"delivered"`, saves, and logs
  `hook_ok`, `event_spooled` (empty `delivery.hook.cmd`), or `nats_published`. Failure logs
  `hook_failed` or `nats_publish_failed` at error with attempts, next try time,
  and error.
- Pending delivery survives provider removal; v2 and v3 migrated pending records
  use sink `spool`. On daemon startup, every pending delivery path is normalized
  to `<paths.spool_dir>/<event_id>.json`; if the file is missing there,
  `ensureEventFile` reconstructs it from the stored event payload. A pending
  record whose sink does not match the configured mode is not delivered: it is
  removed, marked `failed`, and logged as `delivery_sink_mismatch`. A crash after
  publish but before state save can republish the same `event_id`; consumers
  must be idempotent. Delivery is at-least-once within the deadline; expired
  events are deliberate accepted loss after the deadline.
- If pending event file cannot be reconstructed, log `event_file_missing` at
  error with error, remove pending, set `delivery_status:"failed"`.
- Context cancellation during delivery leaves pending unchanged (no attempt
  increment).

### Backpressure and retention

- Outbox caps: `delivery.outbox.max_events` (1000) and `delivery.outbox.max_bytes` (64 MiB) count
  pending entries and stored event payload bytes. Before discovery passes, and
  for each unseen item in the order `enrich -> allow/deny filter -> capacity gate
  for an allowed non-excluded item`, if either cap is reached, pause discovery
  (do not consume unseen items; complete pass metadata is not advanced),
  continue retries/cleanup, log `outbox_full` with counts, and mark health
  degraded. Filtered postings are recorded before the per-item capacity gate and
  do not consume capacity. Capacity freeing publishes `outbox_resumed`.
- NATS mode: terminal event files (`delivered`, `expired`, `failed`, not pending)
  older than `delivery.event_retention_seconds` by file mtime are removed during cleanup;
  pending and unknown files are never removed. Cleanup errors log
  `audit_cleanup_failed`. Local spool files are not auto-deleted.

## Spool consumer contract

- Only regular files named `<event_id>.json` in `paths.spool_dir` are events.
  Consumers ignore dotfiles, `.tmp-*` files, and subdirectories.
- Event files are immutable and complete once published (temp + fsync + rename);
  the daemon may reconstruct a pending file with the same bytes and name.
- In `delivery.mode:"spool"`, the local spool is the authoritative sink and files
  are never auto-deleted. In `delivery.mode:"nats"`, spool files are audit copies
  subject to `event_retention_seconds`; consumers must use NATS for delivery.
- The spool directory provides no ordering guarantee; consumers must not infer
  event order from filenames or directory listing.
- There is no claim, lease, or acknowledgement protocol in the spool. Multiple
  consumers may read the same file; consumers must be idempotent by `event_id`
  and/or `job.id`.
- Consumers treat the spool as read-only. Claiming, checkpoint, and
  acknowledgement state belong in the consumer's own workspace, not in
  `paths.spool_dir`. The daemon does not publish filesystem events or marker
  files for consumers.

## Notification channels

- Channel abstraction lives in `internal/notify`: `Message` is channel-neutral
  (`Kind`, `Title`, `Body`, `Tags`, `Priority`, `Click`), `Channel` has
  `Name`/`Send`, and `Dispatcher` drains a bounded best-effort queue on a worker
  goroutine, closing on daemon exit so `--once` and tests flush deterministically.
- Only `type:"ntfy"` is implemented. `Ntfy` POSTs plain-text body to the
  configured topic URL with `Content-Type: text/plain; charset=utf-8`, plus
  ntfy headers `Title` (sanitized/truncated to 250 runes), `Priority` (1–5),
  `Tags` (comma-separated identifiers), and `Click` only for safe
  `http://`/`https://` URLs. Header values drop control characters/newlines.
  Non-2xx responses and transport/timeout errors are failures; credentials in
  configured URLs are redacted from user-facing test output and errors.
- Notification content:
  - Posting change (`PostingMessage`): title `New job: <title> at <company>`
    (or fallbacks), body with company/title/location(s)/work mode/dates/URL/
    `job.id`/event ID/detail completeness; tags `briefcase` (+ `warning` when
    `status:"unknown"`), priority 3, click=`job.url`. Description text is
    never included.
  - Provider anomaly (`AnomalyMessage`): title `jobs-collector anomaly [source]:
    kind`, body message plus sorted scalar fields, tags `warning`, priority 4.
    Multiple anomalies from one pass are combined into one digest
    (`AnomalyDigestMessage`) with title `jobs-collector anomaly [source]: <kind>
    (<count>)` or `<count> anomalies`; logs and `notifications.alert_cmd` still receive every
    anomaly. Duplicate anomaly notifications are suppressed per source + kind +
    slice/sitemap for `notifications.anomaly_cooldown_seconds` (default 3600).
    `count_mismatch` is excluded from notifications unless
    `notifications.count_mismatch:true`; it remains logged and sent to `notifications.alert_cmd`.
  - Significant events (`SignificantMessage`): `delivery_expired`,
    `delivery_sink_mismatch`, `event_file_missing`, `outbox_full`,
    `nats_unavailable`, `nats_stream_failed`, `nats_connected` with scalar
    fields as body, priority
    4/tags `rotating_light` for errors, 4/`warning` for warnings, 3/
    `information` for recovery.
- Delivery to notification channels is best-effort: failures log
  `notify_failed` at error with `channel`, `kind`, and `error`, but do not
  change event/delivery state or retry state; queue overflow logs
  `notify_dropped` at warn. No notification is retried or persisted.
- `just notify-test [CONFIG] [--url URL] [--type TYPE]` runs
  `cmd/jobs-collector-notify`, which builds the same realistic message through the
  production formatter and sends it via the production ntfy sender to
  configured/default URLs. `--type` selects one message form (`event_emitted`,
  `event_emitted-degraded`, `anomaly`, `nats_unavailable`, `nats_connected`,
  `outbox_full`, `delivery_expired`, `delivery_sink_mismatch`,
  `event_file_missing`); `--list` prints the same list and exits. Without
  config/URL it uses the default topic; it is a live smoke test, not part of
  `just check`.

## Alert hook and logs

Anomalies from provider results are logged as `warn` JSON lines
`{"ts":"<RFC3339 ms UTC>","level":"warn","event":"anomaly","message":"[<source-id>] ...","kind":"...","source":"...", ...scalar context}`
and, if `notifications.alert_cmd` is non-empty, executed as `notifications.alert_cmd <kind> <message>` with
timeout 30s; alert failures log `alert_failed` with `kind`, `source`, and
`error`, non-fatal.

Structured stderr log contract: `ts` UTC RFC3339 ms, `level`
`info|warn|error`, `event`, `message`, plus scalar context. Info events:
`run_start`, `health_listening`, `full_pass`, `fast_pass`, `event_emitted`,
`event_filtered`, `filter_evaluation`, `targeted_pass`,
`filter_file_discovered`, `filter_reloaded`, `hook_ok`, `event_spooled`,
`nats_published`, `nats_connected`, `nats_stream_ready`, `outbox_resumed`,
`run_done`.
Warning/error events:
`anomaly`, `filter_empty`, `filter_reload_failed`, `invalid_item`, `detail_failed`, `hook_failed`,
`nats_unavailable`, `nats_stream_failed`, `nats_publish_failed`, `delivery_sink_mismatch`,
 `delivery_expired`, `outbox_full`, `event_file_missing`, `alert_failed`,
 `notify_failed`, `notify_dropped`, `audit_cleanup_failed`,
 `health_server_failed`, `health_shutdown_failed`.
`event_filtered` carries exactly `posting_id`, `source`, and `discovery`; it must
never include posting description text, matched text, or filter tokens.
`filter_evaluation` is emitted only by a targeted `run <posting-url>` for each
newly processed target before the filter decision, with message `targeted
posting filter evaluated` and fields `source`, `posting_id`, `url`, `title`,
`company`, `locations`, `work_mode`, `detail_complete`, and `filter`. `filter`
carries `allowed`, `reason` (`allowed`, `no_include_match`, or `excluded`), and
non-nil `include`/`exclude` arrays of `{index, field, matcher, matched}`
condition results with zero-based indexes, where a `distance` result adds
`detail`, the comparison made (such as `600 < 14633 km`); it never includes
description text,
`extra`, or include/exclude token values. `targeted_pass` is logged once per
targeted run with message `targeted posting completed`, fields `source`,
`posting_id`, `discovery:"targeted"`, `new` (`0` or `1`), and conditionally
`already_seen`, `fresh`, `filtered`, or `outbox_full`. Ordinary daemon runs emit
neither event.
`filter_empty` is logged at warn when an explicit filter has no conditions and
therefore matches every posting (at startup or after a reload).
`filter_file_discovered` is logged at info with `path` when startup discovers a
default `filter.yaml`/`filter.yml` next to the main config, and its message
mentions that a new posting filter was detected. `filter_reloaded` is logged at
info with no additional fields after a valid filter file reload and message
`new posting filter detected and loaded`. `filter_reload_failed` is logged at
warn with `error` text that must never include filter tokens; the previous
matcher stays active.
Delivery/detail/alert/file failure logs include `error` text; hook stderr is
capped and NATS errors redact credentials. Never log description text,
credentials, or full page bodies.

## Health endpoint

Opt-in via non-empty `health.addr`; daemon binds at startup (configured `:0`
exposes ephemeral port in `health_listening` log); bind failure is fatal. Server
starts after state/spool setup and shuts down on exit with 5 s header timeout and
5 s graceful shutdown. Root `GET /` serves the existing plain-text health index;
exact `GET /health` is the probe (unknown paths 404; other methods 405 with
`Allow: GET`). Responses are JSON plus newline with `Content-Type:
application/json` and `Cache-Control: no-store`.

Response fields: `status`, `last_success_at` (null before first successful cycle),
optional `reason`, and optional `delivery` snapshot:

```json
{
  "status": "degraded",
  "last_success_at": "2026-12-30T17:17:07.144Z",
  "reason": "outbox_full",
  "delivery": {
    "sink": "nats",
    "pending_events": 1000,
    "pending_bytes": 67108864,
    "oldest_pending_at": "2026-12-30T16:00:00.000Z",
    "nats_connected": false
  }
}
```

Status precedence/codes:

- `degraded` (503) — outbox full (`reason:"outbox_full"`) or NATS sink error
  (`reason:"nats_unavailable"`).
- `starting` (503) — no completed cycle yet and not degraded.
- `stale` (503) — last successful cycle older than `2 * polling.fast_interval_seconds`
  (`reason:"stale"`).
- `ok` (200) — recent cycle and no degradation.

`delivery.sink` is `spool` in local-spool mode and `nats` in NATS mode.
`nats_connected` appears only for NATS mode. Health responses expose no paths,
config, credentials, or posting content. The heartbeat is marked only after a
full cycle (passes, pending deliveries, cleanup) completes without cancellation;
degradation overrides success.

## State file `{paths.state_dir}/state.json` (version 4)

```json
{
  "version": 4,
  "seen": {
    "rbc:R-0000195394": {
      "first_seen_at": "2026-12-30T17:17:07.144Z",
      "detected_at": "2026-12-30T17:17:07.144Z",
      "discovery": "widgets",
      "event_id": "06c407b1-248a-4b34-a01d-81f14f465e3f",
      "detail_complete": true,
      "delivery_status": "pending",
      "last_seen_at": "2026-12-30T17:17:07.144Z"
    }
  },
  "pending_delivery": {
    "06c407b1-248a-4b34-a01d-81f14f465e3f": {
      "posting_id": "rbc:R-0000195394",
      "path": "/var/lib/jobs-collector/spool/06c407b1-248a-4b34-a01d-81f14f465e3f.json",
      "sha256": "…",
      "sink": "spool",
      "attempts": 0,
      "next_try_at": "2026-12-30T17:17:07.144Z",
      "expires_at": "2026-12-31T17:17:07.144Z",
      "event": "{compact event JSON}\n"
    }
  },
  "meta": {
    "providers": {
      "rbc": {
        "backfill_done": true,
        "last_fast_at": "2026-12-30T17:17:07.144Z",
        "last_full_at": "2026-12-30T17:17:07.144Z"
      }
    }
  }
}
```

- `delivery_status`: `pending`, `delivered`, `expired`, `failed`, or `filtered`.
- `sink`: `spool` or `nats`. `spool` is the local-spool delivery path (hook
  optional); it does not assert that `delivery.hook.cmd` is configured.
  Baseline entries have empty event ID/detected, no pending record,
  `detail_complete:true`, and `delivery_status:"delivered"` as a settled/no-event
  sentinel.
- Filtered entries (new postings rejected by `filter`) have no pending delivery
  or event file and use this exact entry shape with empty `event_id` and
  `detected_at`:
  ```json
  {
    "first_seen_at": "<clock time>",
    "detected_at": "",
    "discovery": "<widgets|search|sitemap|feed>",
    "event_id": "",
    "detail_complete": "<enrichment result>",
    "delivery_status": "filtered",
    "last_seen_at": "<last observed time>"
  }
  ```
  Later passes skip filtered entries like any other seen entry (Full may update
  `last_seen_at`). Older v3 binaries reject v4 state; v4 key order otherwise
  stays unchanged.
- Fresh/load initializes `seen`, `pending_delivery`, and `meta.providers` non-nil.
  Validate every `seen` key and `pending_delivery.posting_id` with
  `source.SplitID`; reject invalid statuses/sinks. State saves atomically (temp in
  state dir, fsync, rename, dir fsync) after every mutation.
- Missing file → fresh v4 state. Malformed JSON, unknown fields, v1, or other
  unknown versions → fatal without overwriting. Version 3 migration in memory:
  preserve `seen`/`meta`; map pending sink `"hook"` to `"spool"`; daemon startup
  normalizes pending paths into `paths.spool_dir`. Version 2 migration in memory:
  preserve `seen`/`meta`; map legacy `pending_summon` records to
  `pending_delivery` with `sink:"spool"` and original payload bytes; map
  `detail_done` to `detail_complete`; derive delivery status from old delivered/
  pending fields. Migrated pending records with empty `expires_at` use their
  detected timestamp plus current delivery max age.

## Algorithm decisions

1. **Full pass:** as RBC/Fast section; incomplete sitemap passes do not advance
   backfill/full metadata; baseline seeding and replay semantics follow R3.
2. **Fast pass:** collect unique items across slices; unseen items emit sorted;
   update `last_fast_at` after an uninterrupted pass. If outbox fills mid-pass,
   stop emitting, leave remaining items unseen for a later pass, do not advance
   metadata, and log `outbox_full`.
3. **Emit new posting:** call `Enrich` up to 3 total attempts. On success use
   the enriched record; on failure log `detail_failed` with attempts/error and
   use the `Posting(item)` fallback; without a title, log `invalid_item` and
   leave the item unseen. The daemon sets `source.posting_id`, `status` and
   `description_complete`. Evaluate the posting filter on that final
   record: a non-match saves seen with `delivery_status:"filtered"` and logs
   `event_filtered` without creating event, pending, delivery, or notification.
   For an allowed posting check outbox capacity (if full, leave it unseen and
   interrupt the pass). Then build final event bytes/sha; save seen + pending
   delivery state; write event file atomically; log `event_emitted`; attempt
   delivery immediately. No later enrichment update exists.
4. **Pending deliveries:** process due or expired entries sorted by event ID;
   verify/recreate file; expire at deadline as above; otherwise attempt current
   sink; update state and logs. Publish/hook failures do not stop the loop.
5. **Audit cleanup:** NATS mode removes terminal non-pending files older than
   retention as above; local spool mode leaves files untouched.
6. **Health:** after cycle, update delivery snapshot/reason and mark success if
   context is active; degradation has priority.
7. **Untrusted content:** HTML/JSON values are data only; never shell-
   interpolated; alert messages contain fixed text plus integer counts and
   validated sitemap URLs/reqIds; logs never include posting bodies or secrets.

## Package interfaces

- `internal/config`: `Config`, `Config.FilterFileDiscovered()`, `SourceConfig`, `FilterConfig`, `FilterCondition`, `Load(path) (Config, error)`, `LoadFilterFile(path) (FilterConfig, error)`, defaults and validation.
- `internal/filter`: `Matcher`, `New(config.FilterConfig)`, `(*Matcher).Matches(event.Job) bool`.
- `internal/source`: `PostingID`, `SplitID`, `HTTPSettings`, `Item`, `Anomaly`, `Result`, `Provider`.
- `internal/registry`: `Build(cfg) (map[string]source.Provider, error)`.
- `internal/event`: `Event`, `Job` and its parts, `Seal`, `Marshal`, `Day`, `Region`, `Country`, `Text`, `NewUUIDv4`, enum constants.
- `internal/htmltext`: `Markdown`.
- `internal/rbc`: `Options`, `Provider`, `NewProvider`, client/parsers, `NormalizeReqID`, `ReqIDFromJobURL`, `ExtractDetail`.
- `internal/scotiabank`: `Options`, `Provider`, `NewProvider`, `NewClient`, search/feed/detail client methods and parsers, `canonicalJobURL`, `parseLocations`.
- `internal/state`: `Store`, `Open(stateDir)`, `State()`, `Save()`, `Close()`, `State`, `SeenEntry`, `PendingDelivery`, `Meta`, `ProviderMeta`.
- `internal/deliver`: `WriteAtomic(dir, name, data)`, `Hook(ctx, argv, timeout, stateDir, eventID, path, sha)`, `Alert(ctx, argv, timeout, kind, message)`.
- `internal/natsdeliver`: `Options`, `Publisher`, `New(opts)`, `Publish(ctx, subject, msgID, payload)`, `Connected()`, `Close()`.
- `internal/notify`: `Message`, `Channel`, `Ntfy`, `NewNtfy(url, timeout)`,
  `PostingMessage`, `AnomalyMessage`, `SignificantMessage`,
  `SignificantMessageForLevel`, `FieldsBody`, `Dispatcher`.
- `cmd/jobs-collector-notify`: live notification test command
  (`--config`, `--url`, `--type`, `--list`, positional config, exit 0/1/2).
- `internal/daemon`: `Run(ctx, cfg, once, full, stderr) error`; internal provider/sink seams for fake tests; health server/tracker.
- `internal/termui`: human TTY log presentation; non-TTY JSON preserved.

HTTP behavior (RBC client): every request `User-Agent: <config.http.user_agent>`;
`/widgets` adds JSON content/accept and `Referer`/`Origin` from base URL; detail
GET `Accept: text/html`; sitemap GET `Accept: application/xml`. Timeouts
`http.request_timeout_seconds`; retries `http.max_retries` with backoff/Retry-After bounded;
body caps protect memory. Detail requests serialized with
`http.detail_min_interval_ms` throttle per adapter.

HTTP behavior (Scotiabank client): every request `User-Agent: <config.http.user_agent>`;
search/detail `Accept: text/html,application/xhtml+xml`; feed
`Accept: application/rss+xml,application/xml;q=0.9,text/xml;q=0.8`. Timeouts,
retry/backoff and detail throttle follow the same config bounds; decoded body
caps are 2 MiB search/detail and 64 MiB streaming feed.

## Deployment

Checked-in `etc/config.yaml` targets the generic system paths
`paths.state_dir: "/var/lib/jobs-collector"`,
`paths.spool_dir: "/var/lib/jobs-collector/spool"`, `delivery.mode: "nats"`,
`delivery.nats.url: "nats://127.0.0.1:4222"`, `delivery.hook.cmd: []`,
`health.addr: "127.0.0.1:8080"`, `notifications.channels: [{"type":"ntfy"}]` targeting
`https://ntfy.sh/jobs-alert`, and sources `rbc`, `scotiabank`, `td`, `bmo`,
`cibc`, `desjardins` and `nbc`. The optional
`filter` block is commented out so quick-start copies emit all postings; uncommenting it
enables the Posting filter rules above. A generic standalone mapping example lives at
`etc/filter.yaml`. The default delivery
mode is still `spool`; NATS users configure `delivery.mode: "nats"` and `delivery.nats.*`.
The systemd unit is `deploy/jobs-collector.service`; it runs the foreground
form, never `-d`. A single-node
JetStream with persistent file storage is assumed for the first deployment.

## Verification

Run from repo root:

```sh
just check
just build
test -x bin/jobs-collector
bin/jobs-collector >/dev/null 2>&1; test "$?" -eq 2
just test ./internal/source ./internal/registry ./internal/daemon \
  -run 'TestPostingID|TestProviderScopedIDsAndEmitOnce|TestProviderBackfillIndependent' -v
just test ./internal/config ./internal/daemon \
  -run 'TestLoadValid|TestLoadRejectsInvalid|TestLoadEnv|TestHealthEndpointLifecycle|TestHealthListenFailure' -v
just test ./internal/event ./internal/rbc ./internal/scotiabank ./internal/workday ./internal/avature ./internal/state ./internal/deliver ./internal/natsdeliver ./internal/notify -v
just notify-test --list
just notify-test --type anomaly --url http://127.0.0.1:<capture-port>/topic
```

Prove malformed adapter config has no side effects with a temporary config that
uses unknown source type and confirm state/spool dirs are absent. Prove malformed
state is fatal without overwriting. Unit tests must remain offline: fixtures,
`httptest`, and fake NATS publishers only.
