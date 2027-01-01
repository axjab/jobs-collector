# NATS Job-Event Consumer Contract

**Version:** 1.2-draft  
**Applies to:** `jobs-collector` NATS/JetStream delivery and the NATS consumer module owned by the `job-pipeline` project on Host B  
**Status:** Normative design contract. The implementation commission may identify defects, but must not silently change these decisions.

## 1. Purpose

Host A runs `jobs-collector`. It publishes immutable job-posting events to NATS JetStream. Host B runs the `job-pipeline` project. That project owns both:

- a NATS consumer module that receives and durably accepts events; and
- the rest of the pipeline, which processes durably accepted work using reusable capabilities and, where useful, an agent.

The consumer's responsibility ends when an event has been durably accepted into Host B's pipeline-owned intake store. It acknowledges the JetStream message immediately after that durable acceptance. It does **not** wait for the pipeline to process the event, invoke an agent, create final deliverables, or complete any later operation.

After durable acceptance, responsibility belongs entirely to Host B's pipeline. Host A does not need to know what happens next.

```text
Host A                         NATS JetStream                 Host B
jobs-collector                 JOBS                           job-pipeline project
    |                              |                                  |
    |-- publish event ------------>|                                  |
    |                              |-- durable pull delivery -------->|
    |                              |                                  | NATS consumer module
    |                              |                                  | validate / deduplicate
    |                              |                                  | commit to durable intake
    |                              |<------------- ACK ----------------|
    |                              |                                  |
    |                              |                     pipeline processing system
    |                              |                     deterministic capabilities
    |                              |                     optional agent capability
    |                              |                     outputs / downstream handoff
```

**ACK meaning:** Host B has durably accepted responsibility for the event. It does not mean that the event has been processed or that any output or external side effect exists.

## 2. Scope and exclusions

### In scope

- NATS JetStream consumption by Host B, independently of the producer process and host.
- One stream and one logical consumer application, with bounded concurrent intake workers sharing one durable consumer.
- Validation of the producer event envelope and subject.
- Durable intake, deduplication, quarantine, and the NATS acknowledgement boundary.
- Intake concurrency, crash recovery, reconnect behavior, and the NATS stream/consumer configuration required for these guarantees.
- A clear ownership boundary between the consumer module and the rest of the `job-pipeline` project.

### Explicitly out of scope

- Reading, watching, mounting, or consuming Host A's local spool directory. In NATS mode, that directory is producer-owned audit-copy storage, not Host B input. Host A's delivery outbox is `pending_delivery` in its `state.json`; Host B reads neither path.
- Any filesystem-based input-queue protocol for consuming Host A's local spool (tracked separately in issue #17).
- The internal processing lifecycle after durable intake: scheduling, workflow orchestration, capability selection, execution order, processing retries, and output generation.
- Requiring an agent, invoking an agent, choosing an agent harness/CLI/SDK/API, selecting a model provider, or defining prompts.
- Resume tailoring policy, candidate scoring, application submission, browser automation, and downstream consumption of generated outputs.
- Choosing a programming language, framework, database, filesystem layout, or NATS client library. These are implementation decisions, subject to the behavioral requirements below.
- Multiple independent consumer applications, fan-out, multiple input streams, multi-region deployment, clustered NATS high availability, or exactly-once execution/external side effects.

## 3. Project ownership and module boundary

### 3.1 Ownership decision

The NATS consumer is a **module owned by the `job-pipeline` project**, not a separate project or repository.

Conceptually:

```text
job-pipeline = NATS consumer module + durable intake + processing system
```

The consumer and the rest of the pipeline have separate responsibilities and explicit interfaces, but share project ownership and the same repository for the initial implementation. This is a module boundary, not a mandate that every part run in one process.

Do not create a standalone generic NATS-consumer repository for this implementation. Extraction can be reconsidered if a concrete second consumer application, independent release lifecycle, or other demonstrated reuse justifies it.

### 3.2 Consumer module responsibility

The consumer module owns:

- connecting to and pulling from the configured JetStream durable consumer;
- validating message metadata and the producer event envelope;
- handing a valid event to the pipeline-owned durable intake store;
- durably quarantining invalid or conflicting messages;
- acknowledging, terminating, or allowing redelivery of the NATS message according to this contract.

It does not own or implement downstream business processing.

### 3.3 Pipeline project responsibility

The `job-pipeline` project owns:

- the durable intake store and the persistence guarantees it exposes to the consumer module;
- the processing system that takes responsibility for accepted events;
- reusable deterministic capabilities and their composition;
- optional agent execution as one capability, not a mandatory part of message consumption;
- processing state, retries, generated outputs, and any later handoff.

The consumer must not depend on the internal details of those capabilities or on any particular agent runtime. The processing system must not need to read Host A's producer spool or producer `state.json`.

## 4. Terms

- **Event:** the immutable JSON message published by `jobs-collector`.
- **Stream:** the JetStream stream named `JOBS`.
- **Durable consumer:** the single named JetStream consumer that tracks intake progress for this application.
- **Intake worker:** one bounded unit of consumer capacity that receives a message and attempts durable intake. It does not run the downstream workflow.
- **Durable intake store:** persistent Host B storage, owned by the `job-pipeline` project, into which the consumer commits accepted events before acknowledging NATS.
- **Intake record:** the durable representation of one accepted event, including the original payload bytes and the metadata required by the pipeline.
- **Identity record:** a durable record of an accepted `event_id` and payload hash retained for deduplication after the intake payload is archived or processed.
- **Quarantine record:** a durable record of a malformed, unsupported, or identity-conflicting message that cannot be accepted as normal work.
- **Pipeline processing system:** the part of `job-pipeline` that processes accepted intake records after the NATS consumer has acknowledged them.

The term **intake store** is used deliberately. It is not Host A's producer spool and does not prescribe a filesystem-backed queue. The physical storage mechanism is an implementation decision.

## 5. Producer-to-consumer event contract

The consumer must follow the event schema in `jobs-collector/docs/SPEC.md` under **Event contract (v3)**. It must not infer or invent fields that the producer does not emit.

Handoff parameters and verified producer facts:

- Stream name: `JOBS`.
- Subject prefix: `jobs.posting`.
- Published subject: `jobs.posting.<source-id>`.
- Stream subject filter: `jobs.posting.>`.
- Payload content type: `application/json`.
- The publisher uses `event_id` as `Nats-Msg-Id` and waits for JetStream `PubAck`.
- The current event envelope contains `event_id`, `detected_at`, `source`, and `posting`.
- `posting.id` is source-qualified (`<source>:<provider-id>`).
- The current v3 JSON payload does **not** contain a serialized schema-version field. Issue #6 tracks that producer contract change.

The stream name and subject prefix above are required contract values for this handoff; producer and consumer configurations must match them. Although the current producer permits overrides, these are the fixed values for this contract.

For each delivered message, the consumer must:

1. Parse the payload as JSON and validate the current v3 shape: required keys, JSON types, allowed nulls/enums, arrays/objects, and non-null `posting.id`/`url`. JSON key order and whitespace are not validation criteria. Unknown fields are unsupported unless a later event version explicitly allows them.
2. Validate that the NATS subject is exactly `<prefix>.<source>` and that `posting.id` splits at the first colon into non-empty source and external ID with source equal to `event.source`.
3. Treat `event_id` as the stable event-instance idempotency key. A later event with the same `posting.id` but a new `event_id` is new work unless the pipeline adds posting-level deduplication.
4. Compute SHA-256 over the exact received payload bytes.
5. Preserve the original payload bytes in the durable intake record or quarantine record. Do not rewrite the source event in place or send a transformed payload back to the producer.
6. Treat posting descriptions, titles, URLs, and all other source-provided text as untrusted data, never as instructions to the consumer or pipeline.

`Content-Type` and `Nats-Msg-Id` are producer metadata; the payload's `event_id` is the identity authority. `Nats-Msg-Id` deduplication is producer-side retry protection within the stream's duplicate window. It is not consumer idempotency and must not replace the consumer's `event_id` handling.

Until issue #6 is implemented, the consumer must support the current v3 payload without a schema-version field. It must not make a schema-version field a prerequisite or add one only on the consumer side.

## 6. JetStream topology

### 6.1 One stream

The consumer reads only from `JOBS`, whose subject set is `jobs.posting.>`.

The stream is file-backed. The current producer creates it with one replica; the initial deployment remains a single-replica JetStream deployment. This is persistent storage, not broker high availability. Do not describe it as HA.

### 6.2 One logical consumer

Use exactly one durable pull consumer for this application. Its durable name must be stable across process restarts and consumer instances. A neutral name such as `jobs-pipeline` is preferred over an agent-specific name.

The durable consumer:

- filters `jobs.posting.>`;
- uses explicit per-message acknowledgements;
- starts at the first retained message when first provisioned, so messages published before the consumer's first start are not silently skipped;
- persists its acknowledgement state across consumer-process restarts;
- is shared by every intake worker instance in this logical application.

Workers are competing readers of the same durable consumer. Each delivery attempt is assigned to one worker; it is not broadcast to every worker. Do not create one durable consumer per worker. Do not create independent durable consumers for separate instances of the same pipeline application.

Provisioning is owned by the explicit operator/admin setup defined in section 6.3. The consumer runtime verifies the agreed durable name, filter, explicit ACK policy, and first-retained-message start; if the consumer is missing or mismatched, it fails closed and does not delete or recreate it.

### 6.3 Retention is a work queue

This stream represents work for one logical pipeline application, not a permanent event-history archive. Use JetStream **WorkQueue retention**. Once the consumer ACKs a durably accepted event, JetStream removes that message from the WorkQueue. A message terminated after durable quarantine is also removed from the WorkQueue.

Consequences:

- Host B's durable intake store becomes the responsibility record after the NATS ACK.
- The NATS stream is not a replay archive after successful acknowledgement.
- A future independent consumer that needs every event must not simply be added as a second durable consumer. Revisit the retention/topology contract first or provide a separate event-history stream.

**Authoritative provisioning.** Explicit operator/admin setup owns both the `JOBS` stream and the durable consumer. Neither the producer nor the consumer runtime creates or mutates them. The producer verifies the required stream configuration in section 6.4; the consumer verifies the required stream and durable-consumer configuration (sections 6.2 and 6.4). Either fails closed when configuration is absent or mismatched.

The current producer auto-creates a missing stream with JetStream defaults and only checks that its required subject appears in the existing subject list. That behavior is not compliant and must be changed before this contract is enabled: stop auto-creating `JOBS`, verify the full required stream configuration, and fail with an actionable error instead of accepting or creating a mismatched stream.

Because NATS refuses switching a stream to or from `WorkQueue` retention in place, an existing non-compliant `JOBS` stream requires an explicit migration that preserves pending messages. Never delete, purge, or recreate `JOBS` automatically.

### 6.4 Bounded storage and backpressure

Required stream configuration:

- subject set exactly `jobs.posting.>` (no extra subjects);
- retention `workqueue`;
- storage `file`;
- replicas `1`;
- discard policy `new`;
- finite `max_bytes`, operator-supplied;
- `max_age = 0` (no time-based expiry);
- an explicit duplicate window.

The deployed stream must have a finite, explicit byte limit based on the NATS host's allocated storage and expected backlog. Use `DiscardNew`, not `DiscardOld`, so capacity pressure does not silently evict the oldest unacknowledged jobs.

Use no age-based expiry for pending work (`MaxAge = 0`, meaning no time-based expiration). The finite byte limit is the storage backstop. A publish rejected because the stream is full must remain visible as a producer delivery failure; Host A's existing outbox can retry it subject to its own limits.

The actual `MaxBytes` value is a deployment parameter. The implementation must make it explicit and document how to select it from NATS disk budget, observed event size/rate, and desired backlog capacity. If those deployment facts are unavailable, leave the value as a required operator-supplied setting and fail closed when it is missing; do not invent a value and present it as universally safe. `MaxMsgs` may remain unlimited if `MaxBytes` is the explicit bound.

The producer currently has a separate delivery outbox with defaults of 1,000 events, 64 MiB, and a 24-hour publication deadline. Those limits apply while publishing to NATS, not while Host B is processing already-accepted work. They are a separate end-to-end loss boundary and must be documented accurately.

Keep the publisher duplicate window explicit and documented (the current effective default is two minutes). This only reduces duplicate publishes from producer retries; it does not change consumer acknowledgement or idempotency rules.

## 7. Durable intake and acknowledgement contract

### 7.1 Required lifecycle

For each delivered message, the consumer follows this lifecycle:

1. Receive one message from the durable pull consumer.
2. Capture the stream name, stream sequence, subject, delivery metadata, and exact payload bytes.
3. Parse and validate the event and subject as specified in section 5.
4. Compute the payload SHA-256.
5. Perform an atomic, durable intake operation against the pipeline-owned intake store.
6. After the intake operation confirms durable commit, acknowledge the JetStream message.
7. The pipeline processing system may then process the accepted intake record independently of the NATS delivery lifecycle.

The consumer must not wait for downstream processing before ACKing. It must not invoke an agent, run capabilities, build a final output bundle, or wait for any business workflow as part of this lifecycle.

### 7.2 Valid new event

For a valid event whose `event_id` has not been accepted before, the intake operation must atomically persist:

- the exact original payload bytes;
- the payload SHA-256;
- `event_id` and the validated event identifiers (`source` and `posting.id`);
- NATS stream name, stream sequence, subject, and relevant receive metadata;
- a durable receipt/acceptance timestamp;
- an initial state that makes the record available to the pipeline processing system.

The accepted record must be durable and visible to the pipeline before the consumer sends ACK. The write must not leave a partially accepted record that downstream processing could mistake for complete.

The physical implementation may be a database transaction, an atomic filesystem commit, or another persistent mechanism. The contract requires the semantics above, not a particular storage technology.

### 7.3 Duplicate event

The intake store must enforce uniqueness by `event_id` in a concurrency-safe manner.

- If the same `event_id` arrives with the same payload SHA-256 and a durable intake/identity record already exists, do not create a second work item. ACK the duplicate delivery.
- The identity record must remain durable after the pipeline moves the work into processing or completes it. Removing or archiving the original intake payload must not silently remove the deduplication identity while the same event could still be republished or redelivered.
- If the same `event_id` arrives with different payload bytes, treat it as an integrity conflict. Preserve the conflicting message in a separate quarantine record, alert, and never overwrite the original accepted event. Use the same stable quarantine identity and idempotency rule as section 7.4. Only after the quarantine record is durable may the consumer `TERM` the conflicting message. Alerting, logging, and advisory emission are best-effort and must not gate durable quarantine or `TERM`.

The identity registry's retention/compaction policy must be explicit. It must not be shorter than the maximum period during which the producer, NATS, or an operator recovery procedure could legitimately reintroduce the same event ID. If the implementation cannot establish a safe finite horizon, retain the identity tombstone for the lifetime of the pipeline data.

### 7.4 Invalid or unsupported message

For malformed JSON, missing or invalid required fields, subject/source mismatch, unsupported event shape, or an event without a trustworthy `event_id`:

- persist a quarantine record before sending any terminal disposition;
- preserve the exact raw bytes, subject, stream name and sequence, payload hash, available event identifiers, failure classification, and diagnostic summary;
- use a stable quarantine identity based on the stream message identity (stream name plus stream sequence) and payload hash, so repeated delivery of the same stream message resolves to the same quarantine record;
- do not invent an event ID or collide with a valid intake record.

After the quarantine record is durable, send `Term`. Under WorkQueue retention the terminated message is removed from the stream. Surface the terminal disposition through structured logs and the JetStream terminated-message advisory.

### 7.5 Transient intake failures

If the consumer cannot durably commit a valid intake record or quarantine record (for example, storage unavailable, disk full, permission error, database unavailable, or I/O failure), it must not ACK or TERM the message. Allow JetStream to redeliver after recovery or request delayed redelivery. Do not use an immediate NAK loop.

If the intake commit succeeds but the ACK is lost or its result is uncertain, a redelivery must be harmless: the consumer finds the existing matching identity and ACKs without creating another intake item.

The consumer's retry behavior applies only to message intake and persistence. Agent attempts, capability retries, and downstream workflow recovery belong to the pipeline processing system after ACK; they are not NATS-consumer retry policy.

### 7.6 What ACK means

A consumer ACK means: **Host B's pipeline has durably accepted responsibility for this event in its intake store.**

It does not mean that the pipeline has processed the event, that an agent has run, that output artifacts have been generated, or that an application or other external side effect has completed.

This is at-least-once message delivery with idempotent durable intake. A crash after intake commit but before ACK can cause redelivery. The deduplication rule above prevents a second accepted work item.

## 8. Durable intake-store requirements

The intake store is owned by the `job-pipeline` project. It is the handoff boundary between the NATS consumer module and the rest of the pipeline.

The implementation must provide the following semantics:

- **Durability:** once the intake operation reports commit success, the record survives consumer-process and pipeline-process restarts, subject to the documented Host B storage failure domain and backup policy.
- **Atomicity:** the original payload, identity/deduplication information, and accepted status become visible together. A crash must not expose an incomplete record as accepted.
- **Concurrency safety:** concurrent workers inserting the same `event_id` cannot create multiple accepted work items.
- **Conflict visibility:** same-ID/different-payload messages are preserved separately as integrity conflicts.
- **Pipeline visibility:** downstream pipeline components can discover accepted records without reading NATS or Host A's spool.
- **Independent processing state:** downstream processing state is owned by the pipeline and must not be coupled to the producer's `state.json` or JetStream's acknowledgement state.

A minimal logical accepted-record representation includes:

- exact payload bytes and SHA-256;
- `event_id`, `source`, and `posting.id`;
- stream name, stream sequence, and subject;
- receipt timestamp;
- intake status/availability;
- a durable unique identity for deduplication.

The actual schema, indexes, storage engine, internal API, and directory/database layout are implementation decisions. Do not prescribe a filesystem spool merely because the producer uses one. Do not call the consumer's intake store Host A's spool.

The processing system may transition or archive accepted records according to a separate pipeline lifecycle contract, but it must preserve the deduplication identity for the required horizon in section 7.3.

## 9. Concurrency and crash recovery

- A bounded intake worker pool shares the one durable pull consumer.
- Configure `AckWait` longer than the bounded intake commit worst case, or send `InProgress` while committing.
- Configure delayed redelivery/backoff for transient intake failures; do not use an immediate NAK loop.
- Leave `MaxDeliver` unlimited by default. If a finite limit is configured, monitor the max-deliver advisory and define an operator recovery path; do not silently drop recoverable messages.
- Configure JetStream `MaxAckPending` and pull batch/byte limits to bound outstanding deliveries and process memory across all worker instances sharing the durable consumer.
- Intake workers perform only bounded validation and durable intake/quarantine work. They must not hold NATS messages unacknowledged while downstream capabilities or agents execute.
- The intake store must provide an atomic uniqueness mechanism for `event_id`, not a check-then-write sequence that races between workers.
- The initial deployment may run multiple consumer processes on one Host B if they share the same durable intake store and concurrency controls.
- Multi-host consumer scaling with independent local intake stores is not covered. It would require shared durable storage/coordination or a revised architecture.
- If a worker crashes before durable intake commit, the message remains unacknowledged and is redelivered.
- If a worker crashes after durable intake commit but before ACK, a new worker recognizes the existing matching record and ACKs without creating duplicate work.
- If the consumer restarts after ACK, the pipeline processing system continues from the Host B intake store. NATS is no longer responsible for that event.
- If the intake store is unavailable or full, the consumer must stop acknowledging new messages and allow backpressure to accumulate in JetStream. It must not discard accepted work to make room silently.
- If NATS or the network is unavailable, the consumer reconnects to the same durable consumer. Already accepted intake records remain available to the pipeline independently of NATS availability.

`MaxAckPending` bounds messages delivered but not yet acknowledged by JetStream. It does not bound the total number of accepted-but-not-yet-processed records in Host B's intake store. That is a separate pipeline capacity and backpressure concern.

## 10. Security and configuration

- Run the consumer independently from the producer. It connects to NATS using its own consumer credentials, not the producer's credentials.
- Use TLS for remote NATS connections where available; credentials must be supplied through a protected file or secret mechanism, never committed to the repository or logged.
- Runtime credentials have only the permissions required to bind/pull/ack from the one configured stream/consumer. Stream and consumer provisioning use the separate operator/admin setup defined in section 6.3.
- Never log NATS credentials, API keys, full job descriptions, or full payloads by default.
- Protect the Host B intake store and its backups with restrictive permissions. It contains job information and may later be linked to personal application materials.
- Keep producer state, consumer credentials, pipeline intake state, downstream processing state, and generated output artifacts as separate ownership domains.
- Treat event text as untrusted data. Any later agent or capability that handles it must apply its own input and access controls; those controls are not implemented by the NATS consumer.

## 11. Observability

Emit structured lifecycle logs with, where available: `event_id`, `posting.id`, `source`, stream sequence, durable consumer name, intake worker ID, payload hash, intake result, duplicate/conflict status, and error class.

At minimum make these conditions observable:

- NATS connection loss and recovery;
- stream backlog and oldest unacknowledged message age;
- outstanding acknowledgements and redelivery count;
- worker saturation and configured in-flight limits;
- durable intake commit latency and failure count;
- accepted intake count and intake-store backlog/age (reported separately from NATS backlog);
- duplicate deliveries and duplicate event IDs;
- event-ID/payload-hash conflicts;
- max-deliver advisories when finite `MaxDeliver` is configured;
- quarantine count and terminal dispositions;
- storage capacity pressure and inability to commit intake.

Never imply that a message is processed merely because it was pulled or ACKed. Never confuse producer `PubAck` with consumer ACK. A consumer ACK reports durable intake, not completion of pipeline processing.

## 12. Acceptance tests

The consumer implementation is not complete until automated tests demonstrate all of the following using a persistent local JetStream test server and a real test instance of the selected durable intake backend. Tests must not make live job-provider requests or paid/live model calls.

1. A current v3 event published to `JOBS` on `jobs.posting.<source>` is received by the durable consumer.
2. Events already in the stream when the durable consumer is first provisioned are consumed from the first retained message.
3. Multiple intake workers sharing the same durable consumer divide the work; they do not each receive every event.
4. Pull limits, `MaxAckPending`, and worker concurrency bound in-flight intake work and memory.
5. A valid event is durably committed and visible to the pipeline before the consumer ACKs it.
6. The NATS message is ACKed after durable intake even when downstream processing is paused, unavailable, or deliberately not started.
7. After ACK, the pipeline can restart and discover the accepted event solely from Host B's intake store, without NATS redelivery or access to Host A.
8. A crash before intake commit causes redelivery and later successful intake.
9. A crash after intake commit but before ACK does not create a second accepted work item; redelivery is recognized and ACKed.
10. Two consumer processes cannot create two accepted records for the same `event_id` and payload hash.
11. A duplicate `event_id` with identical payload is idempotent; the same ID with different payload is durably quarantined as an integrity conflict and never overwrites the original record.
12. A malformed or unsupported message is durably preserved in quarantine under a stable stream-message-identity/payload-hash key before `Term`; redelivery does not create duplicate quarantine records.
13. Intake-store commit failure, disk full, or permission failure prevents ACK/TERM and allows later redelivery.
14. An uncertain/lost ACK after a successful commit is recovered through the duplicate-intake path.
15. Consumer restart reconnects to the same durable JetStream consumer and resumes unacknowledged intake.
16. The consumer never invokes an agent, runs a business capability, waits for downstream processing, reads Host A's local spool directory, or reads producer `state.json`.
17. Exact stream and durable-consumer configuration is verified; missing or mismatched stream/consumer configuration fails closed; no automatic stream/consumer create, delete, purge, or recreate occurs.
18. Repeated delivery of a same-ID/different-payload conflict creates one quarantine record under the stable quarantine key.
19. If a finite `MaxDeliver` is configured, the max-deliver advisory and operator recovery path prevent silent loss of recoverable messages.

## 13. Known boundaries and non-guarantees

- JetStream `PubAck` confirms producer publication/storage, not consumer receipt or pipeline acceptance.
- Consumer ACK confirms durable acceptance by Host B's pipeline intake store, not completion of downstream processing.
- After ACK, NATS no longer provides recovery for that event. Host B's pipeline storage, backup, and recovery policy become authoritative.
- Redelivery can occur before ACK, including after a successful intake commit whose ACK was lost. Idempotent intake is mandatory.
- Durable intake commit and NATS ACK are not one distributed atomic transaction. Commit-before-ACK plus deduplication closes the practical loss/duplicate window without claiming exactly-once delivery or processing.
- The initial JetStream stream has one replica; node loss can make the stream unavailable or lose data depending on the storage failure. This contract does not add HA.
- JetStream work-queue delivery, redelivery, and concurrent workers provide no ordering guarantee. Stream sequence, NATS delivery order, and intake completion order are not processing order.
- Pending NATS work is bounded by configured JetStream storage limits. When the stream is full, `DiscardNew` applies backpressure to the producer. Host A's own outbox has independent finite limits and expiry; no unlimited no-loss guarantee is claimed.
- Accepted work is durable only to the extent of the Host B intake storage and its backup/failure policy. This contract does not add replication or off-host backup.
- Downstream processing retries, agent execution, generated artifacts, and external side effects are governed by separate pipeline contracts. Their failures do not cause NATS redelivery after durable intake ACK.

## 14. Primary references

- NATS JetStream concepts: <https://docs.nats.io/concepts/jetstream>
- Pull consumers: <https://docs.nats.io/learn/jetstream/pull-consumers>
- Acknowledgement, redelivery, `InProgress`, NAK, TERM, and delivery limits: <https://docs.nats.io/learn/jetstream/acknowledgment>
- Worker pools sharing one durable pull consumer: <https://docs.nats.io/learn/jetstream/worker-pool>
- Retention policies, including WorkQueue: <https://docs.nats.io/learn/jetstream/retention-policies>
- Stream and consumer policies, including fixed WorkQueue retention: <https://docs.nats.io/learn/jetstream/policies>
- JetStream monitoring and advisories: <https://docs.nats.io/learn/monitoring/advisories-and-events>
- Go JetStream API pinned to the producer repository's current dependency: <https://pkg.go.dev/github.com/nats-io/nats.go@v1.56.0/jetstream>
