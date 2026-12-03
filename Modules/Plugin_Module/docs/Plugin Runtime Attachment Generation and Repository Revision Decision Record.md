# Plugin Runtime Attachment Generation and Repository Revision Decision Record

**ADR:** PLR-ADR-0009  
**Status:** Accepted  
**Accepted:** 2026-12-03  
**Related:** PLR-ADR-0007, Plugin Runtime Attachment Persistence Contract, Plugin Bootstrap Control Protocol v2 Contract

## 1. Context

The Host runtime attachment repository currently exposes one `Generation` field. Its compare-and-swap operation increments that value for every state transition. Bootstrap Protocol v2 also carries an attachment generation, and the Host Bootstrap connection owner uses a generation to reject stale connections.

Those values have different lifetimes:

- A repository revision changes whenever a persisted attachment record is updated.
- An attachment generation identifies one logical Host-to-Bootstrap attachment and must remain stable for the lifetime of the authenticated connection associated with it.

Using one counter for both purposes makes a connection appear stale after an ordinary state transition. It also makes a delayed cleanup or replacement ambiguous when the record revision advances independently of the live attachment.

PR #165 adds a generation-safe connection owner, but it intentionally does not yet bind that owner to persisted attachment transitions. This decision defines the invariant required before that composition is implemented.

## 2. Decision

The Host attachment model MUST distinguish two values.

### D1 — Immutable attachment generation

Each logical runtime attachment MUST have an `AttachmentGeneration`:

- It is assigned when a new attachment attempt is durably created.
- It is positive and monotonically advances when a new logical attachment supersedes a prior attachment for the same runtime identity.
- It remains unchanged across state transitions, heartbeats, process observations, and repository updates within that attachment.
- It is included in Bootstrap Protocol v2 handshake evidence and dispatcher identity.
- The Host Bootstrap connection owner MUST key lookups, replacement, and removal by the exact RuntimeIdentity and AttachmentGeneration pair.
- A delayed callback from an older attachment generation MUST NOT remove or replace the current attachment.

### D2 — Mutable repository revision

Each persisted attachment record MUST also have a `Revision`:

- It is positive and monotonically increments for every successful compare-and-swap update.
- It is used exclusively for optimistic concurrency and persistence fencing.
- It MUST NOT be sent in Bootstrap Protocol v2 messages.
- It MUST NOT be used as a connection-owner key.
- State transitions MUST preserve AttachmentGeneration and advance Revision exactly once.

### D3 — Persistence and migration

The Host attachment schema MUST persist both values independently. The repository API MUST require the expected Revision for compare-and-swap and reject attempts to mutate AttachmentGeneration through ordinary state updates.

The schema migration from the current single-generation representation MUST be transactional and fail closed. Existing records have no live authenticated Bootstrap session that survives Host restart; migration MAY initialize AttachmentGeneration from the stored Generation value and initialize Revision to 1. The migration MUST preserve RuntimeIdentity, state, process locator, workspace/endpoint locators, launch operation ID, and timestamps. It MUST reject unsupported future schema versions and must not silently discard records.

New attachment creation MUST establish a new AttachmentGeneration according to the repository's monotonic allocation rule and initialize Revision to 1.

### D4 — Protocol and owner invariants

The same AttachmentGeneration value MUST be used by:

1. The durable Host attachment record.
2. Bootstrap Protocol v2 HandshakeEvidence.
3. The Host Bootstrap connection owner's Adopt/Get/Remove operations.
4. Any delayed lifecycle or process callback that can mutate or clean up the attachment.

The mutable Revision is only a repository concurrency token and MUST never leak into protocol identity.

### D5 — Fail-closed behavior

- A missing, zero, stale, or mismatched AttachmentGeneration rejects connection adoption.
- A Revision conflict rejects the persistence update without closing or replacing a valid connection.
- A stale attachment callback cannot mutate a newer attachment or close its connection.
- A process restart requires a fresh OS peer authentication and Bootstrap v2 handshake; a persisted generation is not proof of a live session.
- Runtime IPC v1 remains separate and unchanged.
- This decision does not authorize Plugin activation or enable payload execution.

## 3. Consequences

The current Host attachment repository API and schema require a follow-up implementation migration before the Host can safely compose persistence with Bootstrap connection ownership. The existing `Generation` field MUST NOT be wired directly into both the connection owner and repository revision checks.

The implementation should be delivered as a focused PR with:

- Schema migration and migration tests from the current schema.
- Separate AttachmentGeneration and Revision fields in the record and repository API.
- CAS tests proving state transitions preserve attachment generation and increment revision.
- Stale-generation and stale-revision tests proving their independent behavior.
- Compatibility tests proving Bootstrap handshake and connection-owner keys use AttachmentGeneration only.

## 4. Non-goals

This decision does not implement the Host listener, peer authenticator, Bootstrap handshake orchestration, lifecycle dispatcher coordinator, startup reattachment, process containment, or production activation. Those remain separate integration and platform acceptance gates.
