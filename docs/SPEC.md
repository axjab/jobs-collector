# SPEC — jobs-ingress (iteration i002)

## Goal

`jobs-ingress`: a provider-neutral Go daemon that watches configured job sources
through small Go adapters, dedups postings by source-qualified identity in a
persistent v2 state file, enriches from provider detail pages, and delivers one
event per new posting atomically into a spool inbox before invoking a summon
hook — independent of career-ops. RBC is the first adapter, not the daemon's
domain model.

## Requirements (R1–R8)

- **R1 Sources.** Config selects one or more adapters as
  `{id, type, options}`. `type: "rbc"` uses RBC's `/widgets` live listing index
  plus `/sitemap_index.xml` reconciliation; future providers implement the same
  Go `source.Provider` interface and one registry switch case. There is no
  declarative JSON/HTML/XML scraping DSL.
- **R2 Identity.** Every posting identity is source-qualified:
  `posting_id = sourceID + ":" + externalID`. Network requests use the
  provider-native external ID (RBC canonical `R-0000xxxxxxxx`). Renaming a
  configured source ID changes the identity prefix; existing `rbc:…` entries
  are not reused under a new ID. No silent identity fallback: an adapter item
  with an empty external ID is skipped and logged as `invalid_item`; a stored
  posting ID that cannot be split is fatal.
- **R3 Dedup and completeness.** Persistent seen ledger keyed by complete
  `posting_id`; emit each posting once across widgets, sitemap, slices,
  providers, and reruns. Per-provider metadata tracks `backfill_done`; a newly
  configured provider gets its own independent baseline when
  `backfill_emit: false`, even if other providers are already backfilled.
  Sitemaps provide completeness for RBC; widgets provide monitoring; alert on
  unique sitemap reqIds ≠ widgets `totalHits`, failed page, or page cap. No
  pruning of unseen/removed postings or providers.
- **R4 Event contract.** One JSON object per new `posting_id` with the exact
  fields in the contract below. `source` is the configured provider ID (RBC
  example: `"rbc"`).
- **R5 Detail enrichment.** The adapter fetches and parses its own detail page
  and rejects detail data whose native identity does not match the item. Prefer
  detail before emitting; if detail fails, emit with adapter fallback fields
  (`description_text: null`, `closes_at: null`, `is_repost: false`) and retry
  enrichment.
- **R6 Delivery.** Atomic write `{event_id}.json` into the spool inbox, then
  summon with `event_id`, absolute path, and sha256. Retries reuse the same
  `event_id`, path, and sha256; pending delivery works even if the provider was
  removed from config. The daemon never edits tracker/report/pipeline files.
- **R7 Untrusted content.** Posting content is untrusted data, never
  instructions; never log description text, credentials, or full page bodies.
- **R8 Watch strategy.** Fast loop polls each configured provider every 30–60 s
  (default 45 s ±10% jitter) on a global tick; each provider independently runs a
  full pass when `last_full_at + full_interval_seconds` is due. First run (or a
  newly added provider) backfills that provider with a full pass. Execution is
  sequential: no goroutines; a slow provider delays the next source.

Out of scope: the event consumer/agent runner, ack/disposition files,
evaluation, tailoring, application automation, career-ops integration, trackers,
reports, profiles, push channels beyond logs/`alert_cmd`, removal/closure events,
retention/pruning, databases/brokers, and provider-specific scraping languages.

## Constraints

- Single host, one OS user, Go 1.26 required. External Go modules are limited
  to `internal/termui` and its CLI presentation wiring (Bubble Tea v2.4.2,
  Lip Gloss v2.1.2, colorprofile v0.4.3, x/term v0.2.2); adapters, event,
  state, delivery, config, daemon, and health code stay standard library only.
- The daemon writes only inside configured `state_dir` and `inbox_dir`; never
  career-ops or `{DATA_ROOT}` files.
- Config still requires explicit paths; no daemon code introduces `/var/lib`
  defaults or reads `/var/lib/rbc-jobs`.
- Unit tests use fixtures and `httptest` only; they make zero live network calls.
- RBC live `/widgets` needs a browser-like `User-Agent`; `selected_fields` city
  values are case-sensitive (`OTTAWA`, `GATINEAU`).

## CLI

```
jobs-ingress --config <path> [--once] [--full]
```

- `--config` required; `--full` only with `--once`.
- `--once` runs one cycle: for each source in sorted ID order, full pass when
  `--full` or `meta.providers[id].backfill_done == false`; then fast pass for
  each source; then due pending summons; then detail-enrichment retries.
- Without `--once`: loop. At startup run a full pass for each provider whose
  `backfill_done == false`; then fast pass for each source, pending summons,
  enrichment retries, sleep to the next global fast tick, and run a full pass
  for each provider whose `last_full_at + full_interval_seconds` is due.
  SIGTERM/SIGINT finish the current atomic step, save state, exit 0.
- Exit codes: 0 completed (anomalies/per-item failures never change exit code);
  1 fatal (invalid config/state/options, state/inbox I/O error, lock held);
  2 usage error.
- Interactive `stderr` is human-readable; redirected or non-TTY `stderr`
  retains the canonical JSON log lines byte-for-byte. Empty or `dumb` `TERM`,
  and renderer startup/failure fallback, use plain human lines without terminal
  control sequences.
- Single instance: non-blocking `flock` on `{state_dir}/lock`.
- Provider construction (`registry.Build`) happens before `state.Open` and inbox
  creation, so unknown source types or malformed adapter options leave no state
  directories, locks, inbox files, or network requests.

## Config (JSON, unknown fields rejected)

```json
{
  "state_dir": "/var/lib/jobs-ingress",
  "inbox_dir": "/var/lib/jobs-ingress/inbox",
  "user_agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
  "fast_interval_seconds": 45,
  "full_interval_seconds": 3600,
  "request_timeout_seconds": 20,
  "max_retries": 3,
  "detail_min_interval_ms": 1000,
  "backfill_emit": false,
  "detail_retry_batch": 10,
  "summon_timeout_seconds": 60,
  "summon_cmd": ["/usr/local/bin/jobs-ingress-summon"],
  "alert_cmd": [],
  "health_addr": "",
  "sources": [
    {
      "id": "rbc",
      "type": "rbc",
      "options": {
        "base_url": "https://jobs.rbc.com",
        "slices": [
          {"name": "ottawa-gatineau", "selected_fields": {"city": ["OTTAWA", "GATINEAU"]}},
          {"name": "keywords-example", "keywords": "analyst"}
        ]
      }
    }
  ]
}
```

Global validation: `state_dir`, `inbox_dir`, `user_agent` non-empty; intervals ≥ 1
(full ≥ 60); `request_timeout_seconds` ≥ 1; `max_retries` ≥ 0;
`detail_min_interval_ms` ≥ 0; `detail_retry_batch` ≥ 0;
`summon_timeout_seconds` ≥ 1; `summon_cmd` non-empty argv; `alert_cmd` optional;
`health_addr` optional (empty disables the endpoint; non-empty must be a TCP
`host:port` address with a decimal port 0–65535); at least one source; source IDs
unique and matching `^[a-z0-9][a-z0-9_-]*$`;
source types non-empty; each source `options` is a non-null JSON object. Strict
unknown-field and trailing-data rejection remains at the top level.
`backfill_emit` is one daemon-wide boolean applied independently to each source.
`state_dir` and `inbox_dir` are created (0750) if missing, after provider build.

### Source configuration and adapter contract

`SourceConfig` is `{ID, Type, Options json.RawMessage}`. `registry.Build(cfg)`
maps global HTTP fields into `source.HTTPSettings{UserAgent,
RequestTimeoutSeconds, MaxRetries, DetailMinIntervalMS}`, iterates `cfg.Sources`,
and constructs adapters with one explicit switch (`"rbc"` → `rbc.NewProvider`).
Unknown type fails with `source "<id>": unknown source type "<type>"`. Adapters
receive their raw options plus `HTTPSettings`, not the daemon config.

`internal/source` contract:

```go
type Item struct {
    ID         string // assigned by daemon only after discovery
    ExternalID string // native provider identifier
    URL        string
    Title      string
    Location   string
    PostedAt   string
}
type Anomaly struct {
    Kind    string
    Message string
    Fields  map[string]any // scalar log context only
}
type Result struct {
    Items      []Item
    Complete   bool // gates Full bookkeeping only; Fast always saves last_fast_at
    Discovery  string
    Stats      map[string]any // scalar log counters only
    Anomalies  []Anomaly
}
type Provider interface {
    Fast(context.Context) Result
    Full(context.Context) Result
    Posting(Item) event.Posting
    Enrich(context.Context, Item) (event.Posting, error)
}
```

Adapters return native `ExternalID` with empty `Item.ID`. The daemon drops items
with empty `ExternalID` and logs a nonfatal `invalid_item` warning with
`source` and `discovery`, then assigns `Item.ID = PostingID(sourceID,
ExternalID)` before dedup/sort by complete ID and delivery. `Posting` is pure
local fallback construction; `Enrich` returns an error unless fetched detail
belongs to `item.ExternalID`. The daemon always sets `posting.ID = item.ID` on
the returned/posting object.

### RBC adapter

`rbc.Options`: `base_url` (required, non-empty, no trailing slash) and `slices`
(each unique non-empty name with non-empty `keywords` or `selected_fields`).
Options are strictly decoded with `DisallowUnknownFields` and trailing-data
rejection. `rbc.Provider` wraps `rbc.Client`; HTTP construction inputs come from
`HTTPSettings`. Client retains `/widgets` refineSearch, `TotalHits`, sitemap
index/locs, detail fetch, retry/backoff, body caps, headers, and per-adapter
detail throttle behavior.

- **Full:** sitemap index → all sitemap URLs (same-host filtering) → unique
  native reqIds → `TotalHits` probe and `count_mismatch`. Index/sitemap failures
  set `Complete=false`; widget probe failure does not. Returns deduped fallback
  items with native reqId, canonical sitemap slug URL, and slug-with-spaces
  title; `Discovery: "sitemap"`, stats `sitemap_unique`/`widgets_total`.
- **Fast:** configured slices with size 100 pagination, 20-page cap and the
  existing three stop conditions; returns deduped items with normalized RBC ID,
  canonical URL, and list title/location/posted-at fallbacks;
  `Discovery: "widgets"`, stats `slices`/`pages`.
- **Anomaly kinds:** `count_mismatch`, `widgets_failed`, `widgets_page_cap`,
  `widgets_bad_response`, `sitemap_index_invalid`, `sitemap_fetch_failed`.
  Message/fields preserve existing RBC kinds/messages/context.
- **Posting fallback:** `company:"RBC"`, no closes/description, `is_repost:false`.
- **Enrich:** fetches detail by native external ID and URL slug (empty URL falls
  back to `job`), rejects mismatched detail reqId, then applies detail fields
  with title/location/postedAt/slug fallbacks, `ClosesAt`, `IsRepost`, and
  `DescriptionText` helpers (all RBC-specific helpers live unexported in
  `internal/rbc`).

## Event contract

Path `{inbox_dir}/{event_id}.json`: UTF-8 compact single-line JSON (no HTML
escaping) + exactly one `\n`. `event_id` lowercase RFC 4122 UUIDv4 from
`crypto/rand`. `detected_at` UTC RFC3339 ms: `2006-01-02T15:04:05.000Z`.

```json
{
  "event_id": "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43",
  "detected_at": "2026-12-29T21:05:00.123Z",
  "source": "rbc",
  "posting": {
    "id": "rbc:R-0000187978",
    "url": "https://jobs.rbc.com/ca/en/job/R-0000187978/Investment-Advisor",
    "company": "RBC",
    "title": "Investment Advisor",
    "location": "NORTH VANCOUVER, British Columbia, Canada",
    "posted_at": "2026-09-15T00:00:00.000+0000",
    "closes_at": "2027-02-22T00:00:00.000+0000",
    "description_text": "Job Description\nGrow your business, your way …",
    "is_repost": false
  }
}
```

Field rules:

- `source`: configured provider ID (e.g. `"rbc"`), set centrally by the daemon.
- `posting.id`: `sourceID + ":" + externalID`; there is no `req_id` field.
- RBC `posting.url`: `{base_url}/ca/en/job/{reqId}/{slug}` where `slug =
  Slugify(title)` (`[A-Za-z0-9]` runs → `-`, trim `-`, truncate 80 bytes, trim
  trailing `-`, fallback `job`); if title is unknown use the sitemap URL slug
  segment.
- RBC `posting.title`: detail `title`; widget fallback list `title`; sitemap-only
  fallback slug with `-` replaced by space.
- RBC `posting.location`: detail `location` (else `cityStateCountry`); widget
  fallback list location/`cityStateCountry`; sitemap-only `""`.
- RBC `posting.posted_at`: detail/widget `postedDate` verbatim; `null` if absent.
- RBC `posting.closes_at`: detail `postingEndDate`; `^\d{4}-\d{2}-\d{2}$` →
  `YYYY-MM-DDT00:00:00.000+0000`; ISO timestamp with timezone copied verbatim;
  else `null`.
- RBC `posting.description_text`: detail description converted to normalized
  plain text (strip script/style and tags, `<br>`/block closes → newline, html
  unescape, normalize CRLF/CR, collapse spaces/tabs, drop empty lines, join
  with `\n`); empty → `null`.
- RBC `posting.is_repost`: true iff detail `postedDateTrack` has more than one
  distinct non-empty entry; false when detail unavailable.
- `company` is adapter-provided (`"RBC"` for RBC).

## Summon hook

`exec` `summon_cmd` plus exactly three positional args:
`<event_id> <absolute_event_path> <sha256hex>` (no provider argument). Working
dir `state_dir`; env inherited. Timeout `summon_timeout_seconds`; kill process
group on timeout. Exit 0 = delivered. Non-zero/timeout/unexecutable = failure:
log `summon_failed` with `posting_id` and `source`-less delivery context, keep
event pending, retry later with the **same** `event_id`, path, and sha256.
Backoff `min(30s * 2^(attempts-1), 600s)` where attempts is failures so far. On
every retry verify file exists with recorded sha256; rewrite atomically from
stored pending payload if missing/different. After exit 0 remove pending and set
`seen[posting_id].delivered = true`. Pending retries and event reconstruction
refer only to `posting_id` and the pending payload, so they continue even if the
source is removed from config.

Enrichment updates: a later detail fetch for an event emitted with
`detail_done: false` rewrites the same `{event_id}.json` atomically (same
`event_id`, original `detected_at`, same event source/posting ID), updates the
pending summon with the new sha256, resets attempts, saves, and re-summons.

## Alert hook and logs

Anomalies from provider results are logged as `warn` JSON lines
`{"ts":"…","level":"warn","event":"anomaly","kind":"…","source":"<source-id>",
"message":"[<source-id>] …", …scalar context}` and, if `alert_cmd` is non-empty,
executed as `alert_cmd <kind> <message>` where message is prefixed
`[<source-id>] ` so providers cannot produce indistinguishable alerts. Timeout
30 s; alert failures log `alert_failed` with `kind` and `source`, non-fatal.
Non-alert failures (`detail_failed`, `summon_failed`, `event_file_missing`,
`alert_failed`, `invalid_item`) are log lines only. All prior `req_id` log fields
are `posting_id`; pass logs carry `source` and `discovery`
(`widgets`/`sitemap`). `event_emitted` carries `source` (provider ID) and
`discovery`. Stats contain only JSON scalars. Never log description text,
credentials, or full page bodies.

The JSON object above (`ts`, `level`, `event`, `message`, plus optional
scalar/context fields) is the canonical daemon record and the exact redirected
`stderr` output. On an interactive TTY the same record is presented inline as
`YYYY-MM-DD HH:MM:SS.mmmZ  LEVEL  message` followed by lexicographically sorted
` · key=value` context fields (no trailing ` · ` when there is no context);
levels are uppercased and padded so messages align, and control runes in
displayed values are replaced with spaces. Presentation never changes fields,
alert payloads, or daemon log rules.

## Health endpoint

Opt-in via non-empty `health_addr`; the daemon binds that TCP address at startup
(configured `:0` exposes the ephemeral port in the `health_listening` log). A
bind failure is fatal (exit 1). The server starts after state/inbox setup and is
shut down during daemon exit; `Serve` and shutdown errors log
`health_server_failed` (error) and `health_shutdown_failed` (warn). Startup logs
`health_listening` with the bound `addr`. The server uses a 5 s header read
timeout and a 5 s graceful shutdown.

Exact route `GET /` returns 200 with the static plain-text `jobs-ingress`,
`ʕ•ᴥ•ʔ`, and `Probe: GET /health` page (`Content-Type: text/plain; charset=utf-8`);
exact route `GET /health` returns the JSON states below; other paths 404 and
non-GET methods on both routes return 405 with `Allow: GET`.
Responses are JSON plus newline with `Content-Type: application/json` and
`Cache-Control: no-store`:

- `503 {"status":"starting","last_success_at":null}` before the first complete
  cycle.
- `200 {"status":"ok","last_success_at":"<ts>"}` when the latest completed cycle
  is at most `2 * fast_interval_seconds` old.
- `503 {"status":"stale","last_success_at":"<ts>"}` when older (strictly `>`).

`last_success_at` uses the state/log UTC RFC3339 ms format. The heartbeat is
marked only after a full cycle (passes, pending summons, enrichment) completes
without cancellation; the endpoint exposes no state, config, or posting content.

## State file `{state_dir}/state.json` (version 2)

```json
{
  "version": 2,
  "seen": {
    "rbc:R-0000187978": {
      "first_seen_at": "2026-12-29T21:00:00.000Z",
      "detected_at": "2026-12-29T21:00:00.000Z",
      "discovery": "widgets",
      "event_id": "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43",
      "detail_done": true,
      "delivered": true,
      "last_seen_at": "2026-12-29T21:45:00.000Z"
    },
    "rbc:R-0000187024": {
      "first_seen_at": "2026-12-29T21:00:00.000Z",
      "detected_at": "",
      "discovery": "sitemap",
      "event_id": "",
      "detail_done": true,
      "delivered": true,
      "last_seen_at": "2026-12-29T21:00:00.000Z"
    }
  },
  "pending_summon": {
    "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43": {
      "posting_id": "rbc:R-0000187978",
      "path": "/var/lib/jobs-ingress/inbox/5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43.json",
      "sha256": "…",
      "attempts": 0,
      "next_try_at": "2026-12-29T21:00:00.000Z",
      "event": "{compact event JSON}"
    }
  },
  "meta": {
    "providers": {
      "rbc": {
        "backfill_done": true,
        "last_fast_at": "2026-12-29T21:45:00.000Z",
        "last_full_at": "2026-12-29T21:00:00.000Z"
      }
    }
  }
}
```

Exact v2 structures: `SeenEntry` fields `first_seen_at`, `detected_at`,
`discovery`, `event_id`, `detail_done`, `delivered`, `last_seen_at`;
`PendingSummon` fields `posting_id`, `path`, `sha256`, `attempts`, `next_try_at`,
`event`; `Meta{Providers map[string]ProviderMeta}`; `ProviderMeta` fields
`backfill_done`, `last_fast_at`, `last_full_at`. Fresh/load init makes `seen`,
`pending_summon`, and `meta.providers` non-nil. Write-only RBC global counters
are dropped; counters live in RBC stats/logs.

Version handling: decode the small `{version}` shape before strict v2 decoding so
an original v1 file reliably returns `state: unsupported state version 1` rather
than an ambiguous unknown-field error. Rejected files are not rewritten. There
is no v1 migration, hidden path discovery, data-directory copy, or legacy
`req_id` acceptance. On v2 load, validate every `seen` key and every
`pending_summon.posting_id` with `source.SplitID`; a malformed complete ID is
fatal as `state: invalid posting id "<id>"` and is not rewritten.

Baseline entries have `event_id: ""`, `detected_at: ""`, `detail_done: true`,
`delivered: true`. Entries with `event_id != "" && detail_done == false` are the
enrichment queue. `pending_summon.event` is the exact event JSON bytes until
summon succeeds and is the sole source for reconstructing the file. State is
saved atomically (temp in `state_dir`, fsync, rename, fsync dir) after every
mutation. Missing file → fresh v2 state; malformed JSON, non-v2 version, unknown
fields or malformed posting IDs → fatal without overwriting.

## Algorithm decisions

1. **Per-provider Full pass:** call `Provider.Full(ctx)`; drop result on context
   cancellation before logging/delivery. Log returned anomalies (source-scoped),
   normalize/dedup/sort items by complete `posting_id`. If that provider has
   `backfill_done == false` and `backfill_emit == false`, insert unseen items as
   silent baseline entries (`discovery` from result, empty event/detected, detail
   done, delivered true, first/last seen = now) and save; otherwise treat unseen
   items as new and emit (sorted ascending). Seen `last_seen_at` refresh and
   metadata advancement (`backfill_done = true`, `last_full_at = now`) happen
   only for complete passes. Incomplete passes may still seed/emit discovered
   items but do not advance `backfill_done`/`last_full_at`. A newly added provider
   always starts with `backfill_done: false` independently of other providers.
2. **Fast pass:** call `Provider.Fast(ctx)`; drop on cancellation; log anomalies;
   normalize/dedup/sort items by complete `posting_id`; emit unseen items in
   sorted order; always update that provider's `last_fast_at = now` (unless
   canceled mid-cycle).
3. **Emit a new posting:** call `Provider.Enrich`; on error log `detail_failed`
   (`posting_id`, `source`) and fall back to `Provider.Posting(item)` with
   `detail_done: false`. Daemon sets `posting.ID = item.ID` and event `source` to
   the configured provider ID. Persist transaction: generate UUID, marshal event
   + sha256; add seen entry (`event_id`, `detected_at = now`, `discovery`,
   `detail_done`, `delivered: false`, first/last seen = now) and pending summon
   (`posting_id`, path, sha256, attempts 0, `next_try_at = now`, event bytes);
   Save; WriteAtomic event file; attempt summon immediately. On detail failure
   `description_text: null`, `closes_at: null`, `is_repost: false`.
4. **Pending summons:** after passes and before each loop sleep, for each entry
   with `next_try_at <= now`, sorted by event ID: verify file sha256; rewrite from
   pending `event` if missing/mismatch; run `Summon`; success deletes pending,
   sets `seen[posting_id].delivered = true`, Save; failure increments attempts,
   sets `next_try_at = now + min(30s * 2^(attempts-1), 600s)`, logs
   `summon_failed`, Save. If pending cannot be rewritten, log `event_file_missing`,
   delete pending, set `delivered = false`, Save.
5. **Detail enrichment:** each cycle take up to `detail_retry_batch` seen entries
   with `event_id != "" && detail_done == false`, sorted by complete
   `posting_id`. Split ID; if the extracted source is not currently configured,
   skip only that entry (pending delivery is unaffected). Otherwise load the
   saved event when readable and reconstruct `Item{ID, ExternalID, URL, Title,
   Location, PostedAt}`; missing/unreadable event falls back to an identity-only
   Item (RBC empty-URL slug fallback `job`). Call that provider's `Enrich`, set
   event source/posting ID, preserve event UUID and original `detected_at`,
   rewrite same file atomically, set pending summon with new sha256 + event
   bytes + attempts 0 + next_try_at now, set `detail_done = true`, Save, then
   summon immediately. On fetch error leave entry queued and log `detail_failed`.
6. **Logs:** one JSON object per line on stderr: `{"ts":"<RFC3339 ms UTC>",
   "level":"info|warn|error","event":"<name>","message":"<text>"}` plus optional
   scalar/context fields. Info events: `run_start`, `health_listening`,
   `full_pass`, `fast_pass`, `event_emitted`, `summon_ok`, `enrichment_ok`,
   `run_done`. Health warning/error events: `health_server_failed`,
   `health_shutdown_failed`. Never log posting description text, credentials, or
   full page bodies.
7. **Untrusted content:** HTML/JSON values are data only; never
   shell-interpolated; alert messages contain fixed text plus integer counts and
   validated sitemap URLs/reqIds.

## Package interfaces

- `internal/config`: `Config`, `SourceConfig`, `Load(path) (Config, error)`.
- `internal/source`: `PostingID(sourceID, externalID)`, `SplitID(id)`,
  `HTTPSettings`, `Item`, `Anomaly`, `Result`, `Provider`.
- `internal/registry`: `Build(cfg config.Config) (map[string]source.Provider, error)`.
- `internal/rbc`: `Options`, `Slice`, `Provider`, `NewProvider(options,
  httpSettings)`, `Client`, `NewClient(baseURL, httpSettings)`, `WidgetsQuery`,
  `ListJob`, `WidgetsPage`, `TotalHits`, `SitemapIndex`, `SitemapLocs`,
  `DetailJob`, `Detail`, `NormalizeReqID`, `ReqIDFromJobURL`, `ExtractDetail`.
- `internal/event`: `Event`, `Posting`, `Marshal`, `NewUUIDv4`.
- `internal/state`: `Store`, `Open(stateDir)`, `State()`, `Save()`, `Close()`,
  `State`, `SeenEntry`, `PendingSummon`, `Meta`, `ProviderMeta`.
- `internal/deliver`: `WriteAtomic(dir, name, data)`, `Summon(ctx, argv,
  timeout, stateDir, eventID, path, sha)`, `Alert(ctx, argv, timeout, kind,
  message)`.
- `internal/daemon`: `Run(ctx, cfg, once, full, stderr) error` (plus unexported
  `runWithProviders` for fake-provider tests, and the optional `/health` tracker
  and server).
- `internal/termui`: `Output`, `NewOutput(io.Writer) *Output`, `Output.Write`,
  `Output.Close` (inline TTY log presentation; non-TTY writes pass through).

HTTP behavior (RBC client): every request `User-Agent: <config.user_agent>`;
`/widgets` adds JSON content/accept and `Referer`/`Origin` from base URL; detail
GET `Accept: text/html`; sitemap GET `Accept: application/xml`. Timeouts
`request_timeout_seconds`; body caps 5 MiB (widgets/detail), 10 MiB (sitemap).
Retry only transport errors and HTTP 429/500/502/503/504, up to `max_retries`
retries after first attempt, backoff `min(2s * 2^(n-1), 30s)`, honoring
`Retry-After` seconds ≤ 120. Other 4xx (including 403) fail immediately. Detail
GETs throttled to `detail_min_interval_ms` between request starts using each
adapter's mutable throttle state.

## Deployment

Checked-in `config.example.json` targets `state_dir: "/var/lib/jobs-ingress"`,
`inbox_dir: "/var/lib/jobs-ingress/inbox"`, `summon_cmd:
["/usr/local/bin/jobs-ingress-summon"]`, `health_addr: ""` (disabled), and one
`rbc` source. Future systemd deploy artifact name is `jobs-ingress.service`.

## Verification

Run from repo root:

```sh
just check
just build
test -x bin/jobs-ingress
bin/jobs-ingress >/dev/null 2>&1; test "$?" -eq 2
just test ./internal/source ./internal/registry ./internal/daemon \
  -run 'TestPostingID|TestProviderScopedIDsAndEmitOnce|TestProviderBackfillIndependent' -v
just test ./internal/config ./internal/daemon \
  -run 'TestLoadValid|TestLoadRejectsInvalid|TestHealthEndpointLifecycle|TestHealthListenFailure' -v
```

Prove malformed adapter config has no side effects with a temporary config valid
globally but containing one source
`{"id":"bad","type":"unknown","options":{}}`, `state_dir=<temp>/state`, and
`inbox_dir=<temp>/inbox`:

```sh
go run ./cmd/jobs-ingress --once --config <temp-config> >/dev/null 2>&1; test "$?" -eq 1
test ! -e <temp>/state -a ! -e <temp>/inbox
```

Prove the clean v1 break by seeding `<temp>/state/state.json` with a v1 shape
under an otherwise valid RBC source config: `--once` exits 1 with
`unsupported state version 1`, no network call, and unchanged state bytes. No
live jobs.rbc.com acceptance is part of i002; unit tests use fixtures/httptest
only and make zero live network calls.
