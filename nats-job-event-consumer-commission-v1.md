# Commission: NATS Job-Event Consumer for `job-pipeline`

**Commission version:** 1.0-draft  
**Prepared by:** Boundary owner / architecture lead  
**Implementation owner:** Host B project (unnamed; provisional name `jobs-pipeline`)  
**Target workspace:** `~/src/UNNAMED_PROJECT-1`  
**Normative contract:** `nats-job-event-consumer-contract-v1.1.md` (`Version: 1.2-draft`, commit `45a35b2da4`)  
**Producer event contract:** `jobs-collector/docs/SPEC.md`, **Event contract (v3)**  
**Status:** Draft for approval; implementation must not start until the prerequisites below are accepted.

The project name is not final. `jobs-pipeline` is provisional; `job-pipeline` in the normative contract refers to the same Host B project until a final name is chosen.

## 1. Objective

Implement the NATS JetStream consumer module and Host B durable intake for the `job-pipeline` project.

The consumer's job is narrow: receive job-posting events from Host A (`jobs-collector`) through NATS JetStream, validate them, durably accept them into Host B's pipeline-owned intake store, and acknowledge the NATS message only after durable acceptance.

That ACK transfers responsibility from Host A to Host B. Everything after durable intake belongs to the pipeline processing system and is outside this commission.

The project does not yet exist. Initialize it in `~/src/UNNAMED_PROJECT-1`.

The long-term goal is for every valid accepted event to be handled by an agent instance that produces files according to Career-ops's terms. That is future scope. This commission must establish a low-coupling intake boundary so later agent processing and file output can be added without changing the NATS consumer or its acknowledgement contract.

The first build is a proof of concept: a dry-run path for every message received through NATS. It must be built incrementally and must not invoke an agent or generate Career-ops files yet.

## 2. Normative inputs

Read these before implementation:

1. The attached/referenced consumer contract:
   - `nats-job-event-consumer-contract-v1.1.md`
   - current header version: `1.2-draft`
   - committed at `45a35b2da4`
2. The producer event schema:
   - `jobs-collector/docs/SPEC.md`, section **Event contract (v3)**
3. The NATS references listed in the consumer contract, especially retention policies, acknowledgement/redelivery, pull consumers, and worker pools.

The consumer contract is authoritative. Do not silently replace its decisions with a different topology, ownership model, or ACK boundary. If an ambiguity or contradiction is found, stop and report it; do not invent a contract change.

## 3. Scope

### In scope

- Initialize the Host B project in `~/src/UNNAMED_PROJECT-1` with a minimal, low-coupling module layout.
- Implement the NATS consumer module owned by the Host B project:
  - connect to and pull from the configured durable JetStream consumer;
  - validate the current v3 event payload and NATS subject;
  - commit valid events atomically and durably to Host B's intake store;
  - enforce `event_id` idempotency;
  - durably quarantine invalid and conflicting messages under the contract's stable key;
  - send ACK only after durable intake commit;
  - send `TERM` only after durable quarantine;
  - allow redelivery without ACK/TERM on transient intake failure.
- Implement Host B's durable intake store and the consumer-facing interface to it.
- Implement bounded concurrent intake workers sharing one durable pull consumer.
- Implement configuration, credentials handling, structured logs, and the required observability from the contract.
- Implement automated acceptance tests covering the contract's section 12.
- Implement a Phase 1 proof-of-concept dry-run path that observes every durably accepted event after ACK and records a dry-run outcome. It must not invoke agents, perform business logic, or generate Career-ops files.
- Produce operator/developer documentation for running and verifying the consumer and dry-run path.

### Out of scope

- The full processing lifecycle after durable intake beyond the Phase 1 dry-run proof: scheduling, workflow orchestration, capability selection, execution order, processing retries, and production output generation.
- Agent-per-event execution, Career-ops file semantics/schemas, and orchestration of agent instances. These require a separate processing contract and commission.
- Agent runtime selection, prompts, model providers, or CLI/SDK choices.
- Resume tailoring, candidate scoring, application submission, browser automation, or other business logic.
- Consuming Host A's local spool directory or reading Host A's `state.json`.
- Changing `jobs-collector`, the Host A producer, as part of this commission.
- Provisioning or modifying production NATS infrastructure.
- Fan-out consumers, multiple input streams, multi-region deployment, clustered NATS HA, or exactly-once execution/external side effects.
- Choosing an agent execution stack.

The project does not exist yet. Choose a minimal implementation stack and repository layout, and record the choice. The contract deliberately leaves language, framework, storage technology, and internal APIs open. Keep the NATS consumer, durable intake, and dry-run/processing boundary separate; do not introduce a framework or generic broker abstraction without a demonstrated need.

## 4. Prerequisites and external dependencies

These are separate work items. The commission may start implementation and local tests before they are complete, but production use must not depend on compensating for them inside the consumer runtime.

1. **Operator/admin NATS provisioning**
   - Provision the `JOBS` JetStream stream with the exact required configuration from the contract (§6.4):
     - subject set exactly `jobs.posting.>`;
     - retention `workqueue`;
     - storage `file`;
     - replicas `1`;
     - discard policy `new`;
     - finite operator-supplied `max_bytes`;
     - `max_age = 0`;
     - explicit duplicate window.
   - Provision one stable durable pull consumer with the contract's filter, explicit ACK policy, and first-retained-message start behavior.
   - Supply separate runtime credentials with only bind/pull/ack permissions.
   - Do not use this commission to create or mutate production streams or consumers.

2. **Host A producer compliance**
   - The current `jobs-collector` auto-creates a missing `JOBS` stream with defaults and only checks that its required subject appears in the existing subject list. The contract requires that to be changed before production enablement: stop auto-creating `JOBS`, verify the required stream configuration, and fail closed on absence or mismatch.
   - Track that producer change separately. The `job-pipeline` implementation must not work around it by creating or accepting a non-compliant stream.
   - Contract-defined values are `JOBS`, `jobs.posting`, and subject filter `jobs.posting.>`.

3. **Test infrastructure**
   - Use a persistent local JetStream test server and a real test instance of the chosen durable intake backend.
   - Tests must not make live job-provider requests or paid/live model calls.

## 5. Required behavior

The consumer contract is normative; this section is a checklist, not a replacement.

- **Validation:** accept the current v3 JSON shape only after validating required keys, types, nulls/enums, arrays/objects, non-null `posting.id`/`url`, exact subject/source match, and `posting.id` source prefix. Do not depend on JSON key order or whitespace; do not require a schema-version field until a producer contract version provides one.
- **Identity:** `event_id` is the event-instance idempotency key. A later event with the same `posting.id` and a new `event_id` is new work unless the pipeline adds posting-level deduplication. `Nats-Msg-Id` is not the consumer identity key.
- **Durable intake:** atomically persist the original payload bytes, SHA-256, identifiers, stream metadata, receipt timestamp, accepted status, and durable identity before ACK. Preserve bytes exactly.
- **ACK boundary:** ACK means durable responsibility accepted by Host B. It never means downstream processing completed.
- **Duplicates and conflicts:** same `event_id` and payload hash is idempotent; same `event_id` with different bytes is quarantined and never overwrites accepted work. Quarantine is idempotent by stream message identity plus payload hash.
- **Invalid messages:** durably quarantine before `TERM`; surface through structured logs and the terminated-message advisory; never invent an event ID.
- **Transient failure:** do not ACK or `TERM`; use delayed redelivery/backoff and `AckWait`/`InProgress` handling from the contract.
- **Provisioning checks:** fail closed on missing or mismatched stream/consumer configuration; never auto-create, delete, purge, or recreate production stream/consumer resources.
- **No ordering assumption:** stream sequence, NATS delivery order, and intake completion order are not processing order.
- **No downstream coupling:** intake workers must not invoke agents, run business capabilities, wait for processing, or read Host A files.
- **Low-coupling handoff:** accepted intake records are the stable boundary to future processing. Downstream workers can be added or replaced without changing the consumer or requiring it to know about agents, Career-ops, or output file formats.
- **Dry-run boundary:** the dry-run path reads only durably accepted intake records after ACK. It is not part of the ACK path; a dry-run failure must recover from the intake store, not cause NATS redelivery or alter consumer semantics.

## 6. Deliverables

1. **Host B project initialized** in `~/src/UNNAMED_PROJECT-1`, with a minimal, low-coupling layout and clear module boundaries.
2. **NATS consumer module**, with clear separation from durable intake and downstream processing.
3. **Durable intake store implementation** providing the contract's durability, atomicity, concurrency-safety, identity, conflict, and pipeline-visibility requirements.
4. **Minimal Phase 1 dry-run path** that observes every durably accepted intake record and records a dry-run outcome without invoking agents or producing Career-ops files.
5. **Configuration and credentials handling** for NATS endpoint, stream/consumer verification, worker/limits, and intake storage; secrets must never be logged or committed.
6. **Observability** implementing the contract's structured logs and operational signals.
7. **Automated tests** covering all contract section 12 acceptance tests plus the POC acceptance criteria, runnable without live provider or model calls.
8. **Operator/developer documentation** covering required provisioned settings, configuration, startup failure behavior, local test setup, dry-run behavior, and the consumer/processing boundary.
9. **Final implementation report** listing changed paths, commands run and results, test evidence, known limitations, and any unresolved questions.

The implementation must not include stubs, placeholders, silent no-op fallbacks, or unverified claims.

### 6.1 Incremental build plan

Build and report in small increments; do not attempt the whole pipeline in one pass.

1. Initialize `~/src/UNNAMED_PROJECT-1`, a persistent local JetStream test harness, and the minimal durable-intake interface.
2. Implement the NATS consumer: validation, durable intake, idempotency, conflict/invalid quarantine, ACK/redelivery, and fail-closed configuration checks.
3. Add concurrency/crash recovery, observability, operator documentation, and the contract section 12 tests.
4. Add the minimal dry-run path for every durably accepted event and prove restart/recovery independently of NATS.
5. Stop and report the proof-of-concept evidence. Do not add agent execution, Career-ops file generation, or downstream workflow.

## 7. Acceptance criteria

The commission is complete only when all of the following are demonstrated:

- Every acceptance test in the consumer contract section 12 passes with a persistent local JetStream server and the real test intake backend.
- The consumer validates the current v3 event contract and rejects unsupported or malformed messages through durable quarantine.
- ACK occurs after durable intake commit and not before; injected crashes before commit, after commit, and around ACK behave as specified.
- Duplicate `event_id` delivery is idempotent; conflicting same-ID payloads are quarantined idempotently and never overwrite accepted records.
- Missing or mismatched stream/consumer configuration fails closed; runtime does not create or modify production topology.
- The project exists at `~/src/UNNAMED_PROJECT-1`; its low-coupling boundaries are documented and do not depend on Host A's spool or `state.json`.
- Every valid event received through NATS is durably accepted and later observed by the dry-run path; invalid and conflicting messages follow the contract's quarantine path. No accepted event is left without a dry-run outcome.
- The dry-run path never invokes an agent, generates Career-ops files, or changes the ACK decision. Restarting it recovers from the intake store without NATS redelivery.
- The consumer never reads Host A's spool or `state.json`, never invokes agents or pipeline capabilities, and never waits for downstream processing before ACK.
- No Career-ops-specific schema, agent runtime, or output-file format is baked into the consumer or intake record; a future processing layer can consume accepted records through the stable boundary.
- Documentation clearly tells an operator what must be provisioned and what failures indicate a configuration problem.
- Verification evidence is reported, including the exact commands used and their results.

## 8. Constraints

- Follow the consumer contract; do not redesign the NATS topology, ACK semantics, or ownership boundary.
- Keep the implementation simple and incremental: no separate spool manager, lifecycle directories, Maildir-style claim protocol, CloudEvents/AMQP dependency, or generic broker framework unless a demonstrated requirement demands it.
- Keep the foundation low-coupling: do not bake agent execution, Career-ops file terms, workflow orchestration, or output schemas into the NATS consumer or durable intake.
- The eventual agent-per-event execution and Career-ops-compatible file generation require a separate processing contract and commission; this commission ends at the proven dry-run boundary.
- Treat `jobs-pipeline` as provisional; do not make it a stable public identifier or wire-contract name. Use `~/src/UNNAMED_PROJECT-1` as the current workspace.
- Do not add dependencies or infrastructure without a concrete requirement demonstrated by the contract or acceptance tests.
- Do not modify `jobs-collector` or production NATS resources in this commission.
- Do not choose the downstream agent execution stack or design the whole pipeline.
- Treat all posting text and event fields as untrusted data.
- If a requirement cannot be met or conflicts with the contract, stop and report the blocker with evidence instead of weakening the guarantee.

## 9. Hand-off and decision rules

- The boundary owner/architecture lead approves this commission and the contract.
- The implementation owner produces an implementation plan first, including chosen storage and module interfaces, then executes incrementally against the plan.
- Check in after each increment in section 6.1 with evidence and any blocker before proceeding.
- Questions about contract meaning go back to the boundary owner; they are not resolved silently in code.
- Any proposed contract amendment must be explicit, reviewed, and approved before implementation changes follow it.
- Completion requires code, tests, documentation, and verification evidence; a plan or partial prototype is not completion.
