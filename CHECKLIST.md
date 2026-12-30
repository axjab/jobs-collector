# CHECKLIST — rbc-jobs-daemon i001

- [ ] `go build ./...`, `go vet ./...`, `go test ./...` pass with fixtures only
  (no live network in tests).
- [ ] Event contract verified: fields, types, canonical URL, `closes_at`
  normalization, `description_text` text, `is_repost`, compact single-line JSON
  + `\n`.
- [ ] Identity and dedup verified: reqId from widgets and sitemap `jobSeqNo`;
  emit-once across slices, widgets+sitemap, and reruns; baseline seeding with
  `backfill_emit: false`.
- [ ] Sources verified: widgets size ≤ 100 with browser UA + headers, 429/5xx
  retries, 403 non-retry; sitemap index → all sitemap files; detail page
  `phApp.ddo.jobDetail.data.job`.
- [ ] Anomalies verified: `count_mismatch`, `widgets_failed`,
  `widgets_page_cap`, `widgets_bad_response`, `sitemap_index_invalid`,
  `sitemap_fetch_failed` logged and sent to `alert_cmd`.
- [ ] Delivery verified: atomic `{event_id}.json` write, sha256, summon argv
  `<event_id> <abs path> <sha256>`, retry with same event_id, pending file
  reconstruction, enrichment rewrite with same event_id and original
  `detected_at`.
- [ ] Untrusted content treated as data; logs contain no description
  text/secrets; writes confined to `state_dir` and `inbox_dir`.
- [ ] Live acceptance reported with pasted output (`ACCEPTANCE-OK`),
  restart/lock check reported.
- [ ] Systemd unit, example config and operator runbook present; no host state
  changed by the coding agent.
- [ ] Diagram shows this iteration only (no agent runner, evaluation, apply or
  other DRAFT-only components). *(Diagram artifacts live under the archived
  iteration folder; this repo documents only i001 components.)*
