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
| Upstream sources | External | RBC jobs site and Scotiabank jobs site expose search/feed listings and detail pages over HTTP. |
| Adapters | `jobs-collector` binary | Each adapter fetches its provider's pages, parses provider-native IDs and returns postings plus bounded detail enrichment. |
| Daemon core | `jobs-collector` binary | Normalizes postings to `<source>:<external-id>`, deduplicates against `state.json`, enriches details (up to 3 attempts), and builds one immutable event per new canonical posting. |
| Posting filter | `jobs-collector` binary | Applies include/exclude rules; an omitted filter matches all. A standalone `filter_file` hot-reloads at pass boundaries. Disallowed postings are recorded once as filtered and produce no event. |
| Sinks | External | One active sink per run: local spool files by default, or NATS JetStream when configured. |

## Outputs and side paths

- **Local spool** (default): writes each allowed event atomically to
  `paths.inbox_dir/<event_id>.json`. If `delivery.hook.cmd` is configured, the
  delivery hook runs with the event ID, absolute event path and SHA-256; its
  working state is durable and retried under the delivery deadline.
- **NATS JetStream** (optional, `delivery.mode: "nats"`): publishes the same
  event bytes to stream `JOBS` under `jobs.posting.<source>`, using
  `Nats-Msg-Id: <event_id>` for deduplication and waiting for acknowledgement.
  `delivery.hook.cmd` must be empty in this mode.
- **Operational alerts** (best-effort): the daemon core sends operational
  notifications to configured ntfy channels and, when configured, runs
  `notifications.alert_cmd <kind> <message>` for anomalies, delivery failures,
  outbox saturation and NATS outage/recovery. They never affect event or
  delivery state. Job-listing notifications are not part of the collector;
  listing delivery belongs to the future event consumer.

## Boundaries

- **`jobs-collector binary`** contains the RBC adapter, Scotiabank adapter,
  daemon core and posting filter. Adapters are in-process Go packages compiled
  into the same binary, not separate services.
- **External** are the upstream job sites, local spool, NATS JetStream,
  delivery hook, operational alerts and alert hook.
- State (`paths.state_dir/state.json`) and spool inbox files
  (`paths.inbox_dir/`) are host-local files owned by the daemon.

## Diagram artifacts

- `architecture.gif` — animated preview shown above and in the README.
- `daemon-architecture.html` — Archify interactive HTML/SVG diagram.
- The diagram is a data-oriented view; details on contracts, schedules,
  retries and configuration defaults live in [SPEC.md](SPEC.md).
