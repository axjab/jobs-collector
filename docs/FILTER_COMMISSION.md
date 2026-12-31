# Commission — provider-neutral posting filter

> Implementation amendment (approved during PR #4): filter keys are
> `include`/`exclude` with `containing`/`one_of`; empty filters are valid
> match-all with a `filter_empty` warning; exclusion-only filters allow all
> non-excluded postings; filtered postings are evaluated before the per-item
> outbox capacity gate.

## Goal

Add one daemon-level filter that decides which newly discovered postings become
events (delivered and notified). It applies uniformly to every source and to both
Fast and Full discoveries. A posting that does not match produces **no event, no
delivery, no notification**, and is recorded once as seen.

## Architecture constraints

Current pipeline: provider discovers `source.Item` → daemon normalizes/dedups →
`Enrich` (≤3 tries) → `emitNew` (event JSON, seen ledger, `pending_delivery`,
spool/NATS, `PostingMessage` notification) → delivery loop.

- **Do not implement filtering with RBC `slices`, provider options, or search
  queries.** Slices are RBC-only `/widgets` discovery hints. `Full` sitemap
  discovery is unfiltered, and slices never gate notifications. Leave adapters,
  registry, and slices unchanged.
- Filtering is not discovery, completeness, backfill, or `count_mismatch`
  filtering. All providers still discover/reconcile everything; `count_mismatch`
  and anomalies are unchanged. Baseline seeding (`polling.backfill_emit: false`)
  behaves exactly as today (no enrich, no filter evaluation, no event).
- No retroactive replay: already-seen postings are never re-evaluated when the
  filter is added or changed.

## Where to match

Evaluate the **final canonical `event.Posting` candidate** after the existing
`Enrich` attempts (enriched posting on success, provider `Posting(item)` fallback
on failure), inside the emit path, before creating event UUID/state/notification/
delivery.

Do **not** prefilter `source.Item`: it lacks canonical fields consistently across
providers and passes (e.g. RBC sitemap items have no location or work mode).
Enrichment therefore still runs for unseen postings that will be filtered out;
filtering reduces events/notifications/delivery, not detail fetches.

- Match: existing behavior unchanged (same event bytes, state, notification,
  delivery).
- Non-match: write `Seen[posting_id]` with `delivery_status:"filtered"`, empty
  `event_id` and `detected_at`, and populated `first_seen_at`, `last_seen_at`,
  `discovery`, `detail_complete`. Create no `pending_delivery`, event file, hook/
  NATS delivery, or notification. Log `event_filtered` at info with only
  `posting_id`, `source`, `discovery` — never description text or matched text.
- Later passes treat a seen filtered entry like any seen entry (skip; Full may
  update `last_seen_at`).
- Filtered postings must not consume outbox capacity; evaluate the filter before
  any outbox-full break for that posting.

## Config contract

Optional top-level `filter`. Omitted = match everything (current behavior).

```yaml
filter:
  include:
    - { field: location,  containing: [ottawa, gatineau] }
    - { field: work_mode, one_of:     [remote] }
    - { field: title,     containing: [analyst] }
  exclude:
    - { field: title,     containing: [manager] }
```

- `include` and `exclude` are optional condition lists. With `include`
  conditions, a posting matches only if **any** include condition matches (OR);
  with no `include` conditions every posting is allowed. Any matching `exclude`
  condition denies the posting (OR within exclusions; deny wins over allow).
- An explicitly empty filter (`filter: {}` or `filter: null`) is valid, matches
  every posting, and logs `filter_empty` at warn at daemon startup.
- Condition forms (YAML mappings):
  - `{field: <text-field>, containing: [<non-empty strings>]}`
  - `{field: work_mode, one_of: [<subset of onsite|hybrid|remote>]}`
- Text fields: `title`, `company`, `description_text`, `location`.
- Validation (strict YAML decoding like the existing config loader): reject
  unknown condition keys, unknown `field` names, both or neither matcher,
  empty token lists, empty tokens, unknown `work_mode` values, and wrong matcher
  for a field. Errors must name `filter`. Keep strict unknown-key rejection and
  the config loader's duplicate-key/trailing-document rules.
- Matching is Unicode case-insensitive substring (`strings.ToLower`), no regex,
  no glob, no accent folding. Null fields/empty location lists never match.
- `title`/`company`/`description_text`: test the posting field text.
- `location`: test each non-null location subfield (`label`, `city`, `region`,
  `country`) independently; match if any contains any token.
- `work_mode`: exact enum match; null never matches. **Never infer work mode**
  from description or location. RBC always emits `work_mode:null` per SPEC, so a
  `work_mode: remote` filter cannot match RBC postings; catching RBC "remote"
  requires explicitly configuring `description_text` (document that this is
  noisy and matches untrusted body text).
- Config is YAML. Examples, docs, and `config.example.yaml` use YAML; JSON
  remains the wire/state format only (`event` and `state.json` are unchanged).
- Env overrides (`JOBS_COLLECTOR_*`) follow the existing loader conventions. A
  structured top-level `filter` must be overridable via `JOBS_COLLECTOR_FILTER`
  holding a YAML mapping (JSON is valid YAML), parsed and validated identically;
  if the override mechanism lacks object support, add it rather than silently
  ignoring the variable. Keep `config.example.yaml` valid and update pinned
  docs/tests with the YAML conversion.

## State contract

- Add `filtered` to the valid `delivery_status` values in state validation and
  docs. Keep state `version: 3`; no migration required for existing files. Note
  in SPEC that older binaries reject files containing `filtered`.
- Do not add filter fields to the event JSON contract.
- State (`state.json`) and event wire payloads stay JSON; preserve their
  existing key order and update tests that pin state/status/docs.

## Must not

- Filter only in Fast, only in Full, or only at notification time.
- Mark filtered postings as pending/delivered, or omit them from the seen ledger
  (would re-enrich every cycle).
- Retry/filter by provider-specific search semantics or `slices`.
- Set `work_mode: remote` for unknown/remote-sounding postings.
- Log posting/description text, filter matches, or credentials.
- Change state/event serialization from JSON to YAML, or make the filter
  depend on a provider-specific query/config format.
- Add external dependencies.

## Verification

Unit tests with fixtures/`httptest` only (zero live network calls):

- Matcher table: case-insensitivity, all location subfields, null fields, OR
  across `include`, work_mode enum/null, description_text explicit match.
- Fast and Full paths: unmatched unseen posting recorded `filtered`, no event
  file/state pending/notification/delivery; later pass skips it without
  re-enrichment; matched posting emits/delivers/notifies as before.
- Fallback path (`detail_complete:false`) evaluated against fallback posting.
- Applies to at least two source types (RBC and Scotiabank).
- Config validation failures above; state round-trip and validation for
  `filtered`; fresh v3 state compatibility.
- `just check` green; update `docs/SPEC.md` (filter semantics, status,
  logging) and any example documentation needed.
