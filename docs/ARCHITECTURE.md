# Architecture — jobs-collector data flow

`jobs-collector` is a provider-neutral data pipeline: it reads configured job
sources through adapters, deduplicates and enriches postings, filters them, and
emits one immutable JSON event per new allowed posting to a delivery sink.

![Animated jobs-collector data-flow diagram](architecture.gif)

[Open the interactive diagram (HTML/SVG)](daemon-architecture.html) for the
animated flow, hover details and pause/play control.

## Data flow

```text
upstream job sites
  → adapters (inside jobs-collector binary)
  → daemon core
  → posting filter
  → local spool (+ optional delivery hook)  OR  NATS JetStream
```

| Stage | Owned by | Input → output |
| --- | --- | --- |
| Upstream sources | External | RBC and Scotiabank jobs sites, Workday sites (TD, BMO, CIBC, Desjardins) and National Bank's Avature portal expose listings and detail pages over HTTP. |
| Adapters | `jobs-collector` binary | Each adapter fetches its provider's pages, parses provider-native IDs and returns postings plus bounded detail enrichment. |
| Daemon core | `jobs-collector` binary | Normalizes postings to `<source>:<external-id>`, deduplicates against `state.json`, enriches details (up to 3 attempts), and builds one immutable event per new posting, carrying a job record (`docs/job.v1.schema.json`). |
| Posting filter | `jobs-collector` binary | Applies include/exclude rules; an omitted filter matches all. A standalone `filter_file` hot-reloads at pass boundaries. Disallowed postings are recorded once as filtered and produce no event. |
| Sinks | Host-local spool / external NATS | One active sink per run: local spool files by default, or NATS JetStream when configured. |

## Outputs and side paths

- **Local spool** (default): writes each allowed event atomically to
  `paths.spool_dir/<event_id>.json`. If `delivery.hook.cmd` is configured, the
  delivery hook runs with the event ID, absolute event path and SHA-256; the
  delivery outbox in `state.json` is durable and retried under the delivery
  deadline.
- **NATS JetStream** (optional, `delivery.mode: "nats"`): publishes the same
  event bytes to stream `JOBS` under `jobs.posting.<source>`, using
  `Nats-Msg-Id: <event_id>` for publisher-retry deduplication within JetStream's
  duplicate window (NATS default: 2 minutes for the daemon-created stream) and
  waiting for publisher acknowledgement (`PubAck`). Consumers must dedup by
  `event_id`; `PubAck` does not mean downstream processing. `delivery.hook.cmd`
  must be empty in this mode.
- **Operational alerts** (best-effort): the daemon core sends operational
  notifications (anomalies, delivery failures, outbox saturation, NATS
  outage/recovery) to configured ntfy channels and, when configured, runs
  `notifications.alert_cmd <kind> <message>` for source anomalies only. They
  never affect event or delivery state. New-posting notifications are
  deprecated and not shown in the diagram; listing delivery belongs to the
  future event consumer.

## Boundaries

- **`jobs-collector binary`** contains the source adapters, daemon core and
  posting filter. Adapters are in-process Go packages compiled into the same
  binary, not separate services.
- **External** are the upstream job sites, NATS JetStream, delivery hook,
  operational alerts and alert hook.
- State (`paths.state_dir/state.json`) and local spool files
  (`paths.spool_dir/`) are host-local files owned by the daemon. In spool mode
  the spool is the sink; in NATS mode those files are audit copies.

## Diagram artifacts

- `architecture.gif` — animated preview shown above and in the README.
- `daemon-architecture.html` — Archify interactive HTML/SVG diagram.
- The diagram is a data-oriented view; details on contracts, schedules,
  retries and configuration defaults live in [SPEC.md](SPEC.md).
