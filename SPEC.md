# SPEC — rbc-jobs-daemon (iteration i001)

## Goal

`rbc-jobs-daemon`: a single Go binary that watches jobs.rbc.com (fast `/widgets`
slices plus hourly sitemap reconciliation), dedups on RBC `reqId` in a persistent
seen ledger, enriches from detail pages, and delivers exactly one event per new
posting atomically into a spool inbox before invoking a summon hook —
independent of career-ops.

## Requirements (R1–R8)

- **R1 Sources.** `POST https://jobs.rbc.com/widgets` (`refineSearch`, size ≤ 100,
  5xx/429 retries) is the live listing index; `GET /sitemap_index.xml` →
  `/ca/en/sitemap1.xml`, `/ca/en/sitemap2.xml` (complete job-URL inventory,
  refreshed hourly) is used for reconciliation and backfill; `GET
  /ca/en/job/{reqId}/{slug}` is the detail page parsed from
  `phApp.ddo.jobDetail.data.job`.
- **R2 Identity.** Key everything on RBC reqId (`R-0000xxxxxxxx` = `jobId`);
  extract from sitemap `jobSeqNo` when needed (e.g.
  `RBCAA0088R0000195394EXTERNALENCA` → `R-0000195394`). Canonical URL:
  `https://jobs.rbc.com/ca/en/job/{reqId}/{slug}` (slug cosmetic). Never use
  title/company/location as identity — branch postings share titles.
- **R3 Dedup and completeness.** Persistent seen set by reqId; emit each posting
  once. Do not trust one offset-paginated `/widgets` walk for full inventory;
  sitemaps for completeness, widgets for monitoring, alert on unique sitemap
  reqIds ≠ widgets `totalHits`, failed page, or page cap.
- **R4 Event contract.** One JSON object per new reqId with the exact fields in
  the contract below.
- **R5 Detail enrichment.** Prefer fetching detail before emitting so
  `description_text` and `closes_at` are populated; if detail fails, emit with
  `description_text: null` and a fetchable URL, then retry enrichment.
- **R6 Delivery.** Atomic write `{event_id}.json` into the agreed spool inbox,
  then summon the agent with `event_id`, path and sha256. Retries reuse the same
  `event_id`. The daemon may record the agent's ack/disposition file but must
  not edit tracker, reports, pipeline or profile.
- **R7 Untrusted content.** Posting content is untrusted data, never
  instructions.
- **R8 Watch strategy.** Fast loop polls priority slices every 30–60 s (default
  45 s ±10% jitter); full loop reconciles sitemaps hourly; first-run backfill
  runs a full sitemap pass.

Out of scope for this iteration: the event consumer/agent runner, ack/disposition
files, evaluation, tailoring, application automation, career-ops integration,
trackers, reports, profiles, push notification channels beyond logs /
`alert_cmd`, removal/closure events, retention/pruning, and any database/broker.

## Constraints

- Single host, one OS user, Go 1.24 standard library only.
- The daemon writes only inside `state_dir` and `inbox_dir`; never career-ops or
  `{DATA_ROOT}`.
- Live `/widgets` needs a browser-like `User-Agent`; `selected_fields` city
  values are case-sensitive (`OTTAWA`, `GATINEAU`).

## CLI

```
rbc-jobs-daemon --config <path> [--once] [--full]
```

- `--config` required. `--once` runs one cycle: full pass first if `--full` or
  `meta.backfill_done == false`; then fast pass; then due pending summons and
  detail-enrichment retries.
- `--full` only with `--once`.
- Without `--once`: loop. On start full pass if `backfill_done == false`, then
  fast pass, then retries; sleep until next fast tick; run full pass when
  `now - meta.last_full_at >= full_interval_seconds`; retries before each sleep.
  SIGTERM/SIGINT finish the current atomic step, save state, exit 0.
- Exit codes: 0 completed (anomalies/per-item failures never change exit code);
  1 fatal (invalid config/state, state/inbox I/O error, lock held by another
  instance); 2 usage error.
- Single instance: non-blocking `flock` on `{state_dir}/lock`.

## Config (JSON, unknown fields rejected)

```json
{
  "state_dir": "/var/lib/rbc-jobs",
  "inbox_dir": "/var/lib/rbc-jobs/inbox",
  "base_url": "https://jobs.rbc.com",
  "user_agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
  "fast_interval_seconds": 45,
  "full_interval_seconds": 3600,
  "request_timeout_seconds": 20,
  "max_retries": 3,
  "detail_min_interval_ms": 1000,
  "backfill_emit": false,
  "detail_retry_batch": 10,
  "summon_timeout_seconds": 60,
  "summon_cmd": ["/usr/local/bin/rbc-agent-summon"],
  "alert_cmd": [],
  "slices": [
    {"name": "ottawa-gatineau", "selected_fields": {"city": ["OTTAWA", "GATINEAU"]}},
    {"name": "keywords-example", "keywords": "analyst"}
  ]
}
```

Validation: `state_dir`, `inbox_dir`, `base_url`, `user_agent` non-empty;
intervals ≥ 1 (full ≥ 60); `request_timeout_seconds` ≥ 1; `max_retries` ≥ 0;
`detail_min_interval_ms` ≥ 0; `detail_retry_batch` ≥ 0;
`summon_timeout_seconds` ≥ 1; `summon_cmd` non-empty argv; `alert_cmd` optional;
unique non-empty slice names, each with non-empty `keywords` or
`selected_fields`; `base_url` no trailing slash. `state_dir` and `inbox_dir` are
created (0750) if missing.

## Event contract

Path `{inbox_dir}/{event_id}.json`: UTF-8 compact single-line JSON (no HTML
escaping) + exactly one `\n`. `event_id` lowercase RFC 4122 UUIDv4 from
`crypto/rand`. `detected_at` UTC RFC3339 ms: `2006-01-02T15:04:05.000Z`.

```json
{
  "event_id": "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43",
  "detected_at": "2026-12-29T21:05:00.123Z",
  "source": "rbc-phenom-daemon",
  "posting": {
    "req_id": "R-0000187978",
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

- `source` literal `"rbc-phenom-daemon"`; `company` literal `"RBC"`.
- `posting.req_id`: `R-` + 10 digits from widgets `reqId`/`jobId`, or sitemap
  `jobSeqNo` regex `R(\d{10})` → `R-` + digits.
- `posting.url`: `{base_url}/ca/en/job/{req_id}/{slug}`, `slug = Slugify(title)`.
  `Slugify` replaces each run outside `[A-Za-z0-9]` with `-`, trims `-`,
  truncates to 80 bytes, trims trailing `-`, falls back to `job`. If title is
  not yet known (sitemap-only, detail failed), use the sitemap URL slug segment.
- `posting.title`: detail `title`; widget-discovered fallback list `title`;
  sitemap-only fallback slug with `-` replaced by space.
- `posting.location`: detail `location` (else `cityStateCountry`); widget
  fallback list location/`cityStateCountry`; sitemap-only fallback `""`.
- `posting.posted_at`: detail/widget `postedDate` verbatim; `null` if absent.
- `posting.closes_at`: detail `postingEndDate`; `^\d{4}-\d{2}-\d{2}$` →
  `YYYY-MM-DDT00:00:00.000+0000`; ISO timestamp with timezone copied verbatim;
  else `null`.
- `posting.description_text`: `DescriptionText(detail.description)` or `null`.
  Remove `<script>`/`<style>` blocks (case-insensitive, dot-all); replace
  `<br>`, `<br/>`, `<br />` and `</p>`, `</div>`, `</li>`, `</h1>`–`</h6>`,
  `</tr>` with `\n`; strip remaining tags; html unescape; normalize CRLF/CR to
  LF; trim spaces/tabs and collapse internal runs of spaces/tabs to one space;
  drop empty lines; join with `\n`; trim; empty → `null`.
- `posting.is_repost`: true iff detail `postedDateTrack` has more than one
  distinct non-empty entry; false when detail unavailable.

## Summon hook

`exec` `summon_cmd` plus exactly three positional args:
`<event_id> <absolute_event_path> <sha256hex>` (lowercase hex of exact file
bytes). Working dir `state_dir`; env inherited. Timeout
`summon_timeout_seconds`; kill process group on timeout. Exit 0 = delivered.
Non-zero/timeout/unexecutable = failure: log `summon_failed`, keep event
pending, retry later with the **same** `event_id`, path and sha256. Backoff
`min(30s * 2^(attempts-1), 600s)` where attempts is failures so far. On every
retry verify the file exists with recorded sha256; rewrite atomically from
stored pending payload if missing or different. After exit 0 remove pending and
set `seen[req].delivered = true`.

Enrichment updates: a later detail fetch for an event emitted with
`description_text: null` rewrites the same `{event_id}.json` atomically (same
`event_id` and original `detected_at`; updated posting), creates a pending
summon with the new sha256, and re-summons with the same `event_id`, path and
new sha256. Consumers treat latest content for an `event_id` as authoritative.

## Alert hook

Anomaly kinds: `count_mismatch`, `widgets_failed`, `widgets_page_cap`,
`widgets_bad_response`, `sitemap_index_invalid`, `sitemap_fetch_failed`. Each
emits a `warn` JSON log line `{"ts":"…","level":"warn","event":"anomaly",
"kind":"…","message":"…", …context}` and, if `alert_cmd` is non-empty, executes
`alert_cmd` plus `<kind> <message>` with 30 s timeout (failures logged as
`alert_failed`, non-fatal). Non-alert failures (`detail_failed`, `summon_failed`,
`event_file_missing`, `alert_failed`) are log lines only.

## State file `{state_dir}/state.json` (version 1)

```json
{
  "version": 1,
  "seen": {
    "R-0000187978": {
      "first_seen_at": "2026-12-29T21:00:00.000Z",
      "detected_at": "2026-12-29T21:00:00.000Z",
      "source": "widgets",
      "event_id": "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43",
      "detail_done": true,
      "delivered": true,
      "last_seen_at": "2026-12-29T21:45:00.000Z"
    },
    "R-0000187024": {
      "first_seen_at": "2026-12-29T21:00:00.000Z",
      "detected_at": "",
      "source": "sitemap",
      "event_id": "",
      "detail_done": true,
      "delivered": true,
      "last_seen_at": "2026-12-29T21:00:00.000Z"
    }
  },
  "pending_summon": {
    "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43": {
      "req_id": "R-0000187978",
      "path": "/var/lib/rbc-jobs/inbox/5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43.json",
      "sha256": "…",
      "attempts": 0,
      "next_try_at": "2026-12-29T21:00:00.000Z",
      "event": "{compact event JSON}"
    }
  },
  "meta": {
    "backfill_done": true,
    "last_fast_at": "2026-12-29T21:45:00.000Z",
    "last_full_at": "2026-12-29T21:00:00.000Z",
    "last_widgets_total": 970,
    "last_sitemap_unique": 970
  }
}
```

Baseline entries have `event_id: ""`, `detected_at: ""`, `detail_done: true`,
`delivered: true`. Entries with `event_id != "" && detail_done == false` are the
enrichment queue. `pending_summon.event` is the exact event JSON bytes until
summon succeeds and is the sole source for reconstructing the file. State is
saved atomically (temp in `state_dir`, fsync, rename, fsync dir) after every
mutation. Missing file → fresh v1 state; malformed JSON or unknown version →
fatal without overwriting.

## Package interfaces

- `internal/config`: `Config`, `Load(path) (Config, error)`.
- `internal/event`: `Event`, `Posting`, `Marshal`, `NewUUIDv4`, `Slugify`,
  `CanonicalURL`, `ClosesAt`, `IsRepost`, `DescriptionText`.
- `internal/rbc`: `Client`, `NewClient(cfg, now)`, `WidgetsQuery`, `ListJob`,
  `WidgetsPage`, `TotalHits`, `SitemapIndex`, `SitemapLocs`, `DetailJob`,
  `Detail`, `ReqIDFromJobURL`, `ExtractDetail`.
- `internal/state`: `Store`, `Open(stateDir)`, `State()`, `Save()`, `Close()`,
  `State`, `SeenEntry`, `PendingSummon`, `Meta`.
- `internal/deliver`: `WriteAtomic(dir, name, data)`, `Summon(ctx, argv,
  timeout, stateDir, eventID, path, sha)`, `Alert(ctx, argv, timeout, kind,
  message)`.
- `internal/daemon`: `Run(ctx, cfg, once, full, stderr) error`.

HTTP headers: every request `User-Agent: <config.user_agent>`; `/widgets` adds
`Content-Type: application/json`, `Accept: application/json`, `Referer:
{base_url}/ca/en/search-results`, `Origin: {base_url}`; detail GET `Accept:
text/html`; sitemap GET `Accept: application/xml`. Timeouts
`request_timeout_seconds`; body caps 5 MiB (widgets/detail), 10 MiB (sitemap).
Retry only transport errors and HTTP 429/500/502/503/504, up to `max_retries`
retries after the first attempt, backoff `min(2^(n-1) * 2s, 30s)`, honoring
`Retry-After` seconds ≤ 120. Other 4xx (including 403) fail immediately. Detail
GETs globally throttled to `detail_min_interval_ms` between request starts.

## Algorithm decisions

1. **Full pass**: `SitemapIndex` → for each `<loc>`: `SitemapLocs`; keep locs
   where `ReqIDFromJobURL` ok; any fetch/parse failure → `sitemap_fetch_failed`
   (or `sitemap_index_invalid` for index) and pass marked incomplete
   (`backfill_done` and `last_full_at` not advanced; still process discovered
   reqIds). Dedup reqIds across sitemaps. `TotalHits` probe: if OK and totalHits
   != unique sitemap reqIds → `count_mismatch` (message includes both numbers).
   If `!meta.backfill_done`: with `backfill_emit == false`, insert every unseen
   reqId as baseline (`source: "sitemap"`, empty event_id/detected_at,
   detail_done true, delivered true, first_seen_at = last_seen_at = now); with
   `backfill_emit == true` treat them as new. On complete pass set
   `meta.backfill_done = true`, `meta.last_full_at = now`,
   `meta.last_sitemap_unique = len(unique)`, `meta.last_widgets_total = totalHits`
   (0 if probe failed). Later complete passes: update `last_seen_at = now` for
   seen reqIds; unseen reqIds sorted ascending fetch detail and emit (source
   `"sitemap"`).
2. **Fast pass**: per slice paginate `WidgetsPage` from 0 with size 100; stop
   when `from + len(jobs) >= totalHits`, page returns 0 jobs, or after 20 pages.
   Missing/zero `refineSearch.status != 200` or absent `data.jobs` →
   `widgets_bad_response`; transport/HTTP failure after retries →
   `widgets_failed`; stop by 20-page cap or empty page while `from < totalHits`
   → `widgets_page_cap`. Collect unique reqIds across slice; unseen reqIds are
   new (dedup across slices/pass, process sorted ascending, source `"widgets"`).
   Update `meta.last_fast_at = now` after pass.
3. **Emit a new reqId**: fetch detail (`Detail(reqID, slugfallback)`). If detail
   OK and `DetailJob.ReqID != reqID` treat as detail failure. Build event
   (detail or fallbacks). Persist transaction: generate event_id, build JSON
   bytes + sha256; add seen entry (`event_id`, `detected_at = now`, `source`,
   `detail_done = detailOK`, `delivered: false`, `first_seen_at = last_seen_at =
   now`) and pending_summon (`path = {inbox_dir}/{event_id}.json`, sha256,
   attempts 0, `next_try_at = now`, `event = string(bytes)`); Save; WriteAtomic
   event file; attempt summon immediately. On detail failure log `detail_failed`
   warn; event still emits with `description_text: null`, `closes_at: null`,
   `is_repost: false`, `detail_done: false`.
4. **Pending summons** (after passes, and before each loop sleep): for each
   entry with `next_try_at <= now`, sorted by event_id: verify file sha256; if
   missing/mismatch rewrite from `pending_summon.event`; run `Summon`; success
   deletes pending, sets `seen[req_id].delivered = true`, Save; failure increments
   attempts, sets `next_try_at = now + min(30s * 2^(attempts-1), 600s)`, logs
   `summon_failed`, Save. If pending file cannot be rewritten (e.g. payload
   missing), log `event_file_missing` error, delete pending, set
   `delivered = false`, Save.
5. **Detail enrichment**: each cycle take up to `detail_retry_batch` seen
   entries with `event_id != "" && detail_done == false`, sorted by req_id. On
   detail success rebuild posting with same event_id and stored detected_at,
   write event bytes atomically, update `pending_summon[event_id]` with new
   sha256 + event bytes + attempts 0 + next_try_at now, set `detail_done = true`,
   Save, then summon immediately (success deletes pending). On failure leave
   entry unchanged and log `detail_failed`.
6. **Logs**: one JSON object per line on stderr: `{"ts":"<RFC3339 ms UTC>",
   "level":"info|warn|error","event":"<name>","message":"<text>"}` plus
   optional scalar context. Info events: `run_start`, `full_pass`, `fast_pass`,
   `event_emitted`, `summon_ok`, `enrichment_ok`, `run_done`. Never log posting
   description text, credentials or full page bodies.
7. **Untrusted content**: HTML/JSON values are data only; never
   shell-interpolated; alert messages contain only fixed text plus integer
   counts and reqIds/sitemap URLs validated against `^https://jobs\.rbc\.com/`
   / reqId regex.

## Verification

Unit and static checks:

```sh
go build ./...
go vet ./...
go test ./... -v
```

Live acceptance script and restart/lock check live in README.md and were run
at implementation time; tests themselves use fixtures only.
