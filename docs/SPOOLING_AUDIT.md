# Spooling and delivery terminology

## TL;DR

- `jobs-collector` is a **producer-side event collector** with a durable dedup ledger and a durable **delivery outbox** (`pending_delivery` in `state.json`), plus an immutable **local spool** (`paths.spool_dir/<event_id>.json`) or an optional NATS JetStream sink. It is **not** a general spooler, job queue, worker system, or job lifecycle manager.
- **`spool` is the canonical term** for the local filesystem publication area (`paths.spool_dir`, `/var/lib/jobs-collector/spool`) and the `delivery.mode: "spool"` sink. The local-spool sink enum is `spool`; state version is 4.
- The **outbox** is the logical `pending_delivery` state in `state.json`, not the spool directory. `PendingDelivery` records await sink acceptance and do not track downstream consumer processing.
- **`delivered`** means accepted by the configured sink: local spool write (with optional hook exit 0) or JetStream `PubAck`. It never means downstream processing completed.
- **`event_spooled`** means local-spool delivery was accepted with no hook configured; it is not the physical file-write log in hook or NATS modes.
- **`delivery.outbox`**, `pending_delivery`, `delivery.hook`, `hook_ok`, `hook_failed`, `event_emitted`, and `delivery_status` remain distinct concepts and are not renamed to spool terms.
- Architecture remains simple: no spool-manager component, no `ready/processing/completed/failed` directories, no Maildir `new/cur`, no CUPS control/data split, no Postfix queue directories, and no CloudEvents/AMQP dependency.

## Canonical vocabulary

| Term | Definition | Current implementation |
| --- | --- | --- |
| **Posting** | Normalized job listing discovered from a source; payload inside an event. | `event.Posting` |
| **Posting ID** | Source-qualified dedup identity `<source>:<external-id>`. | `source.PostingID`, `seen` key |
| **Event** | Immutable JSON record of one newly detected, allowed posting: envelope + payload. | `event.Event` |
| **Event envelope** | Context fields `event_id`, `detected_at`, `source` surrounding `posting`. | `event.Event` fields |
| **State store** | Durable per-host state file plus lock: seen ledger, provider metadata, delivery outbox. | `internal/state`, `state.json` v4 |
| **Seen ledger** | Map of posting IDs already discovered, with discovery/delivery summary. | `State.Seen` |
| **Outbox / pending delivery** | Durable set of event records awaiting sink acceptance, with retry schedule and payload copy. | `State.PendingDelivery`, `delivery.outbox` |
| **Local spool** | Filesystem publication area containing immutable `<event_id>.json` event files. | `paths.spool_dir` |
| **Sink** | Configured acceptance point: local spool (with optional hook) or NATS JetStream. | `delivery.mode`, `state.SinkSpool` / `SinkNATS` |
| **Delivery hook** | Optional subprocess invoked after local spool write; exit 0 acknowledges delivery. | `delivery.hook.cmd`, `deliver.Hook` |
| **Sink acknowledgement** | Spool write accepted (no hook), hook exited 0, or JetStream returned `PubAck`. | `attemptDelivery` success branch |
| **Consumer / downstream processor** | External reader that processes events; owns its own claim/ack/idempotency state. | Not implemented in daemon |
| **Baseline entry** | Seen posting recorded during `backfill_emit:false` seeding without emitting an event. | `seen` entry with empty `event_id` and status `delivered` |
| **Audit copy** | Local event file written in NATS mode for retention/debugging; not the delivery sink. | `paths.spool_dir` cleanup path |
| **Backpressure** | Pausing new discovery when pending count/bytes hit outbox caps. | `outboxFull`, `outbox_full` log |
| **Spooler / spool manager** | Hypothetical component managing spool queues/workers. | Not present; do not introduce |
| **Queue** | Ordered work buffer with consumer semantics. | NATS JetStream externally; `notify.Dispatcher` only |
| **Dispatcher** | Notification fan-out worker with bounded in-memory queue. | `notify.Dispatcher` |

## Current event and delivery lifecycle

1. **Startup** (`internal/daemon/daemon.go`, `runWithProvidersSinkTarget`): opens the state store (creating `state_dir`, acquiring `{state_dir}/lock`), creates `paths.spool_dir`, normalizes every pending delivery path to `<paths.spool_dir>/<event_id>.json`, and optionally connects the NATS publisher. `state.Open` loads or migrates v2/v3 state to v4.
2. **Discovery and dedup** (`fullPass`/`fastPass`, `internal/daemon/daemon.go`): adapters return source items; the daemon derives source-qualified `posting_id` and checks the `seen` map. Baseline seeding with `polling.backfill_emit:false` writes settled/no-event `seen` entries.
3. **Emission** (`emitNew`): up to three enrichment attempts; filter evaluation; outbox capacity gate; UUIDv4 `event_id`; compact JSON encoding; SHA-256; state save (`seen` pending + `pending_delivery` outbox) before the file write; atomic write to `paths.spool_dir/<event_id>.json` using hidden temp + fsync + rename + directory fsync (`internal/deliver/deliver.go`); `event_emitted`; immediate delivery attempt.
4. **Delivery attempt** (`pendingDeliveries`/`attemptDelivery`, `internal/daemon/delivery.go`): verifies/reconstructs the event file from `PendingDelivery.Event` if missing or hash-mismatched; expires at deadline; for spool mode runs the optional hook (or no-op when empty); for NATS mode publishes exact event bytes to `<prefix>.<source>` with `Content-Type: application/json` and `Nats-Msg-Id: <event_id>`, waiting for `PubAck`.
5. **Success/failure**: success removes pending, sets `seen.delivery_status="delivered"`, saves, and logs `event_spooled`, `hook_ok`, or `nats_published`. Failure increments attempts, schedules exponential backoff `30s * 2^(attempts-1)` capped at 30m, or expires at `delivery.max_age_seconds`. Context cancellation leaves pending unchanged.
6. **Recovery**: a crash after state save but before file write recovers from the stored payload; a crash after hook/NATS acceptance but before state save can repeat the same `event_id` (at-least-once). Missing unrecoverable payloads become `failed`; sink mismatches become `failed`.
7. **Backpressure and cleanup** (`outboxFull`, `cleanupAuditFiles`): pending count/bytes caps pause discovery; filtered postings do not consume capacity. Local spool files are never auto-deleted. In NATS mode, terminal audit files older than `event_retention_seconds` are removed; pending and unknown files are never removed. The seen ledger is never pruned.

## Physical and logical structure

```text
paths.state_dir/                  # /var/lib/jobs-collector
  lock                            # exclusive single-daemon flock
  state.json                      # v4: seen + pending_delivery outbox + meta.providers

paths.spool_dir/                  # /var/lib/jobs-collector/spool (local spool)
  <event_id>.json                 # immutable event file, atomically published
  .tmp-<event_id>.json.<pid>      # transient; never a published event
```

- `paths.spool_dir` stays under `/var/lib/jobs-collector` because local spool files are retained authoritative output, not transient `/var/spool` work.
- NATS mode uses an external JetStream stream `JOBS` under `<delivery.nats.subject_prefix>.>`; local spool files are audit copies.
- No `ready/`, `processing/`, `completed/`, or `failed/` directories: the daemon is the single writer and lifecycle state lives atomically in `state.json`.
- No Maildir `tmp/new/cur` layout: hidden temp + atomic rename provides publication safety; `new/cur` would imply consumer-side move/flag semantics the daemon does not own.
- No CUPS-style control/data file split: `state.json` is mutable control/outbox state; one immutable JSON event is the payload contract.
- No Postfix-style incoming/active/deferred directory queues: one writer, bounded pending map, and scheduled retries meet the contract without multi-process queue machinery.
- If a future consumer needs claiming/acknowledgement, that protocol belongs in the consumer's own workspace, separate from daemon publication.

## Spool consumer contract

`docs/SPEC.md` defines the authoritative contract. Summary:

- Only regular files named `<event_id>.json` in `paths.spool_dir` are events. Ignore dotfiles, `.tmp-*` files, and subdirectories.
- Event files are immutable and complete once published (temp + fsync + rename); the daemon may reconstruct a pending file with the same bytes and name.
- In `delivery.mode:"spool"`, the local spool is the authoritative sink and files are never auto-deleted.
- In `delivery.mode:"nats"`, spool files are audit copies subject to `event_retention_seconds`; consumers must use NATS for delivery.
- The spool directory provides no ordering guarantee; consumers must not infer event order from filenames or directory listing.
- There is no claim, lease, or acknowledgement protocol in the spool. Multiple consumers may read the same file; consumers must be idempotent by `event_id` and/or `posting.id`.
- Consumers treat the spool as read-only. Claiming, checkpoint, and acknowledgement state belong in the consumer's own workspace, not in `paths.spool_dir`. The daemon does not publish filesystem events or marker files for consumers.

## Standards and references

There is no universal formal standard for spooling architecture. FHS standardizes directory semantics; Maildir, CUPS, and Postfix are conventions or implementation designs; CloudEvents and AMQP standardize event/message formats and delivery semantics.

| Reference | What it standardizes / establishes | Reusable patterns | Domain-specific limits | Relevance |
| --- | --- | --- | --- | --- |
| **FHS 3.0** — [/var/spool](https://refspecs.linuxfoundation.org/FHS_3.0/fhs/ch05s14.html), [/var/lib](https://refspecs.linuxfoundation.org/FHS_3.0/fhs/ch05s08.html), [/var/log](https://refspecs.linuxfoundation.org/FHS_3.0/fhs/ch05s10.html) | `/var/spool` = data awaiting later processing, often deleted; `/var/lib` = host-specific runtime state that survives reboot and should not be spooled data; `/var/log` = logs. | Distinguish durable state from transient work; place private state under `/var/lib/<app>`. | Does not define spooler behavior, queues, acknowledgement, or retention policy. | State and retained local spool use `/var/lib/jobs-collector`; a transient `/var/spool` move would imply deletion semantics the daemon does not implement. |
| **Maildir** — [Using maildir format](https://cr.yp.to/proto/maildir.html) | File-based mail delivery convention: one message per unique file; write in `tmp`, atomically rename to `new`; consumers move `new`→`cur` and add flags. | Atomic publication, unique immutable filenames, temporary staging, lock-free per-message reads. | Mail-specific `new`/`cur` claiming and flags. | The spool already uses hidden temp + atomic rename; no consumer claim protocol exists, so `new/cur` is not justified. |
| **CUPS Design Description** — [CUPS.org](https://www.cups.org/doc/spec-design.html) | Spool directory with control files (`c…`, IPP metadata) and data files (`d…`, payload); data removed after print, control cleaned later. | Separate mutable control/metadata from immutable payload; explicit cleanup policy. | Print job/IPP scheduling. | Mutable delivery state is in `state.json`; one bounded JSON event is the immutable contract, so splitting control/data would break atomic publication for no benefit. |
| **Postfix** — [Architecture Overview](https://www.postfix.org/OVERVIEW.html), [qmgr(8)](https://www.postfix.org/qmgr.8.html) | Implementation MTA design: incoming, active, deferred, corrupt, hold queues; limited active window; exponential backoff; delivery agents. | Queue-manager/worker separation, deferred retry, active-window backpressure, explicit delivery status. | SMTP recipients/routing, multi-process scaling, directory-based queues. | `pending_delivery` plus the retry loop is a compact analog; directory queues and worker pools would add complexity without a current requirement. |
| **CloudEvents v1.0.2** — [spec](https://github.com/cloudevents/spec/blob/v1.0.2/cloudevents/spec.md) | Vendor-neutral event format: required `id`, `source`, `specversion`, `type`; optional `time`, `subject`, etc.; `source`+`id` uniqueness; protocol bindings. | Envelope context vs domain data, stable identity, versioning, transport independence. | Event format only; not spooling, queues, or delivery guarantees. | `event.Event` is conceptually envelope + data but not CloudEvents-compliant. An adapter can map later; CloudEvents is not a dependency. |
| **NATS JetStream** — [Publishing](https://docs.nats.io/learn/jetstream/publishing), [Delivery and acknowledgment](https://docs.nats.io/learn/jetstream/delivery-and-acknowledgment), [Headers](https://docs.nats.io/reference/jetstream/api/headers) | Durable streams; `PubAck` confirms stream storage. Consumer delivery/ack (`ack`, `nak`, `term`, in-progress) is separate. `Nats-Msg-Id` suppresses duplicate publishes only within the stream duplicate-tracking window (default 2 minutes unless configured). | Publisher acknowledgement vs consumer acknowledgement; short-window idempotent publish; at-least-once consumption. | Broker/stream semantics; consumers own processing semantics. | The daemon waits for `PubAck` and does not treat it as downstream processing. Consumers dedup by `event_id`; `Nats-Msg-Id` is not durable consumer deduplication. |
| **AMQP 1.0** — [OASIS Part 3: Messaging](https://docs.oasis-open.org/amqp/core/v1.0/os/amqp-core-messaging-v1.0-os.html) | Formal standard for message format and delivery semantics: bare/annotated message, delivery states/outcomes (`accepted`, `rejected`, `released`, `modified`), source/target nodes. | Clear distinction between message envelope, application data, delivery disposition, and receiver processing outcome. | Wire protocol and broker semantics. | Conceptual check only: the daemon has producer-side sink acknowledgement, not receiver processing outcomes. AMQP is not a dependency. |

## Boundaries and explicit non-goals

- Do not rename `delivery.outbox`, `pending_delivery`, `PendingDelivery`, `delivery.hook`, `hook_ok`, `hook_failed`, `event_emitted`, or `delivery_status` to spool terms.
- Do not add a spool-manager component, lifecycle directories, Maildir claiming, CUPS control/data splitting, Postfix queues, CloudEvents/AMQP dependencies, or a database.
- Do not add consumer acknowledgement, lease, or claim state to the daemon; downstream processing is explicitly outside the producer-side delivery contract.
- Local spool files are authoritative and retained in spool mode; NATS-mode local files are audit copies and follow retention cleanup.
