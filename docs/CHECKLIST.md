# CHECKLIST — jobs-ingress i002

- [ ] `just check` (`go build ./...`, `go vet ./...`, `go test ./...`) passes
  with fixtures/httptest only (no live network in tests); `just build` produces
  `bin/jobs-ingress`.
- [ ] CLI `jobs-ingress --config <path> [--once] [--full]` exits 0/1/2 with the
  pinned semantics; no-argument usage exits 2.
- [ ] Human-readable TTY logs verified: interactive `stderr` renders inline
  human lines (`NO_COLOR` disables styling; empty/`dumb` `TERM` and renderer
  failure use plain lines without terminal controls) while non-TTY/redirected
  `stderr` preserves exact JSON records and exit codes.
- [ ] Event contract verified: fields, types, `source` provider ID,
  `posting.id` source-qualified, no `req_id`, canonical URL, `closes_at`
  normalization, `description_text` text, `is_repost`, compact single-line JSON
  + `\n`.
- [ ] Identity and dedup verified: `PostingID`/`SplitID` round trips including
  native colons and empty-component rejection; emit-once across slices,
  widgets+sitemap, same native ID on two providers, and reruns; per-provider
  independent baseline seeding with `backfill_emit: false`.
- [ ] Adapter contract verified: provider options strictly decoded; unknown
  source type errors before state/inbox creation; `invalid_item` warns and skips;
  daemon enforces `posting.ID`; RBC `Enrich` rejects mismatched detail.
- [ ] Sources verified: widgets size ≤ 100 with browser UA + headers, 429/5xx
  retries, 403 non-retry; sitemap index → all sitemap files; detail page
  `phApp.ddo.jobDetail.data.job`.
- [ ] Anomalies verified: `count_mismatch`, `widgets_failed`,
  `widgets_page_cap`, `widgets_bad_response`, `sitemap_index_invalid`,
  `sitemap_fetch_failed` logged with `source` and sent to `alert_cmd` with
  `[<source-id>] ` message prefix.
- [ ] Delivery verified: atomic `{event_id}.json` write, sha256, summon argv
  `<event_id> <abs path> <sha256>`, retry with same event_id, pending file
  reconstruction, enrichment rewrite with same event_id and original
  `detected_at`; pending delivery survives provider removal from config.
- [ ] State v2 verified: exact structures, non-nil maps, malformed posting IDs
  rejected, v1 files rejected as `unsupported state version 1` without rewrite.
- [ ] Optional `/health` verified: empty `health_addr` disables it; valid TCP
  host:port syntax accepted and malformed values rejected; GET returns 503
  starting/stale and 200 ok with JSON headers, 404 unknown path, 405 + Allow GET
  for other methods, bind failure is fatal, lifecycle logs emitted.
- [ ] Untrusted content treated as data; logs contain no description
  text/secrets; writes confined to `state_dir` and `inbox_dir`.
- [ ] Malformed adapter config CLI check leaves no state/inbox dirs; v1 state CLI
  check exits 1 with unchanged bytes; operability audit passes.
- [ ] Docs (`SPEC.md`, `AGENTS.md`, `README.md`, `TASKS.md`) updated; example
  config targets `/var/lib/jobs-ingress` and validates through `registry.Build`.
