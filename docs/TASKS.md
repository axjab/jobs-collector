# TASKS — jobs-ingress i002

Historical i001 task notes below are superseded by the i002 multi-provider
contract in `docs/SPEC.md`. Current instructions: use `just check`, `just build`
(`bin/jobs-ingress`), and `just run [loop|once|full] <config>`; ignore the old
RBC-specific CLI/binary and v1 state references retained only as history.

## i002 — Multi-provider refactor (current)

- Rename module/binary/commands to `jobsingress` / `jobs-ingress`; preserve CLI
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
  `/var/lib/jobs-ingress`, docs, and tests including multi-source proof and
  malformed-config/v1 CLI checks.
- Add opt-in `/health` endpoint (`health_addr`, JSON lifecycle statuses, logs,
  tests) and keep the config/docs contract current.

## i001 — Historical RBC-only draft (superseded)

The former T01–T06 list described `cmd/rbc-jobs-daemon`, global `base_url` and
`slices`, `req_id` event/state fields, and version 1 state. Those contracts are
replaced by i002; see `docs/SPEC.md` and `git history` for the archive.
