# TASKS — rbc-jobs-daemon i001

One commit per task on `main`.

## T01 — Scaffold repo, config, event contract

- **Files:** `go.mod`, `cmd/rbc-jobs-daemon/main.go`, `internal/config/`,
  `internal/event/`, `AGENTS.md`, `SPEC.md`, `TASKS.md`, `CHECKLIST.md`.
- **Interfaces:** `config.Load`, `event.Event`, `event.Posting`,
  `event.Marshal`, `event.NewUUIDv4`, `event.Slugify`, `event.CanonicalURL`,
  `event.ClosesAt`, `event.IsRepost`, `event.DescriptionText`.
- **Acceptance:** `go test ./internal/event ./internal/config -v` passes;
  `rbc-jobs-daemon` with no `--config` exits 2; `go.mod` has no external
  modules.

## T02 — RBC source client and parsers

- **Files:** `internal/rbc/client.go`, `internal/rbc/parse.go`,
  `internal/rbc/client_test.go`, fixtures `testdata/widgets_refine.json`,
  `testdata/sitemap_index.xml`, `testdata/sitemap1.xml`, `testdata/detail.html`.
- **Interfaces:** `rbc.Client`, `NewClient`, `WidgetsQuery`, `ListJob`,
  `WidgetsPage`, `TotalHits`, `SitemapIndex`, `SitemapLocs`, `DetailJob`,
  `Detail`, `ReqIDFromJobURL`, `ExtractDetail`.
- **Acceptance:** `go test ./internal/rbc -v` passes with zero live network
  calls; headers/retries/body caps/throttle/parsers covered.

## T03 — State store and single-instance lock

- **Files:** `internal/state/store.go`, `internal/state/store_test.go`.
- **Interfaces:** `state.Store`, `Open`, `State`, `Save`, `Close`, exact JSON
  shapes for `State`, `SeenEntry`, `PendingSummon`, `Meta`.
- **Acceptance:** `go test ./internal/state -v` passes; atomic save, lock
  conflict, malformed/unknown version rejection, round-trip.

## T04 — Atomic event delivery, summon and alert hooks

- **Files:** `internal/deliver/deliver.go`, `internal/deliver/deliver_test.go`.
- **Interfaces:** `deliver.WriteAtomic`, `deliver.Summon`, `deliver.Alert`.
- **Acceptance:** `go test ./internal/deliver -v` passes; mode 0640, no temp
  left, 3-arg summon, 2-arg alert, process-group timeout kill.

## T05 — Daemon orchestration, CLI and end-to-end tests

- **Files:** `cmd/rbc-jobs-daemon/main.go`, `internal/daemon/daemon.go`,
  `internal/daemon/daemon_test.go`.
- **Interfaces:** `daemon.Run(ctx, cfg, once, full, stderr) error`, JSON log
  and event names per SPEC.
- **Acceptance:** `go test ./... -v` passes; `go vet ./...` clean; named tests
  pass: `TestBackfillSeedsBaseline`, `TestFastPassEmitsOnce`,
  `TestSitemapDiscoversNew`, `TestCountMismatchAlert`,
  `TestSitemapFailureAnomaly`, `TestWidgetsPageCap`,
  `TestWidgetsRetryAndFailure`, `TestDetailFailureEmitsNullAndEnriches`,
  `TestSummonRetrySameEventID`, `TestPendingRecreatesMissingFile`,
  `TestCorruptStateFatal`, `TestNoWritesOutsideStateAndInbox`,
  `TestConfigExampleValid`.

## T06 — Deploy artifacts, docs and final report

- **Files:** `config.example.json`, `deploy/rbc-jobs-daemon.service`,
  `README.md`, keep `AGENTS.md`, `SPEC.md`, `TASKS.md`, `CHECKLIST.md` current.
- **Acceptance:** `go test ./...` passes; `config.example.json` validates; live
  acceptance section checked if network available; no host state changed.
