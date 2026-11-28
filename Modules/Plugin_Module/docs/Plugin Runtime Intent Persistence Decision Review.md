# Plugin Runtime Intent Persistence Decision Review

**Status:** Proposed for owner review  
**Decision scope:** PLR-ADR-0003, D5 and the next runtime implementation sequence  
**Target:** Plugin Module M3 — Runtime & Execution

## Context

The Plugin Module already persists administrative desired state (`Enabled` / `Disabled`) and runtime observation (`Unknown`, `Stopped`, `Starting`, `Running`, `Stopping`, `Failed`). It also has an SDK-neutral `RuntimePort` contract for exact immutable Plugin instances.

It does not yet persist runtime intent. Enable/Disable must remain administrative operations and must not imply that a worker has started or stopped. Start/Stop orchestration must not begin until runtime intent and its persistence/recovery semantics are defined.

This review proposes decisions for the runtime-intent domain and persistence boundary. It does not implement a worker, process launcher, IPC, sandbox, or Start/Stop service.

## Decisions requested

### R1 — Runtime intent vocabulary

**Recommendation: two explicit values, `Stopped` and `Started`.**

Runtime intent answers whether the host has been instructed to keep an eligible Plugin runtime active. It is independent of administrative desired state and runtime observation.

- `Stopped`: no runtime instance should be active.
- `Started`: the Plugin has an explicit start intent; this is not proof of process existence or readiness.
- No implicit default/unspecified value is persisted.

### R2 — Default and migration behavior

**Recommendation: default all existing and newly created lifecycle records to `Stopped`.**

Add a non-null runtime-intent column in the next SQLite schema version. Existing rows migrate to `STOPPED`. This prevents an upgrade from unexpectedly starting previously installed or enabled Plugins.

### R3 — Enable/Disable interaction

**Recommendation: Enable does not start a runtime; Disable atomically sets runtime intent to `Stopped`.**

- Enable changes administrative desired state to `Enabled` and leaves runtime intent `Stopped` unless a separate explicit Start operation has established another state.
- Disable changes administrative desired state to `Disabled` and runtime intent to `Stopped` in the same transaction.
- Enable never implicitly restores a previous Started intent.
- Neither action fabricates a runtime observation. If a worker is still observed Running after Disable, observation remains Running until the host confirms termination; readiness/reconciliation must treat this mismatch as unsafe.

### R4 — Start preconditions and intent

**Recommendation: Start is a separate explicit operation.**

Start may be accepted only when the Plugin is administratively Enabled, its selected immutable version and verified artifact identity are available, and Core authorization succeeds. A successful intent commit sets runtime intent to `Started`; it does not set observation to Running. Running requires authenticated RuntimePort readiness for the exact instance.

### R5 — Stop semantics

**Recommendation: Stop changes intent to `Stopped`; observation changes only after host confirmation.**

A successful Stop operation must not report `Stopped` observation until the exact runtime instance has been confirmed stopped. Graceful stop and forced termination remain RuntimePort/host responsibilities.

### R6 — Operation journal and serialization

**Recommendation: extend the existing lifecycle operation model to cover Start/Stop, retaining one per-Plugin serialization and fencing boundary.**

The same durable lease/fencing mechanism should serialize Enable, Disable, Start, and Stop. Operation identity/fingerprints must include action, caller identity, Plugin identity, and the exact immutable version. Start/Stop-specific runtime-instance evidence must be typed and bounded. Do not create a second independent per-Plugin lease system.

### R7 — Disable while a runtime is active

**Recommendation: Disable revokes runtime intent immediately but does not claim the process is already stopped.**

The transaction sets administrative desired state to Disabled and runtime intent to Stopped. The host must then reconcile/terminate the exact active instance. The subsystem must not report runtime readiness while a Disabled Plugin remains observed Running.

### R8 — Runtime observation authority

**Recommendation: only authenticated host RuntimePort outcomes and reconciliation may update runtime observation.**

Administrative actions, intent commits, elapsed time, persisted process identifiers, or Plugin-reported status must never be treated as proof of runtime health.

### R9 — Host restart and recovery

**Recommendation: invalidate prior runtime-instance handles and set observation to Unknown during recovery; do not auto-start workers.**

Persisted runtime intent remains durable. However, the default automatic restart policy remains disabled. A Started intent after host restart requires an explicit host reconciliation/policy decision and fresh authorization before a new runtime instance is launched. Previous authorization evidence is not a standing grant.

### R10 — Immutable version binding

**Recommendation: every Start operation captures the exact selected Plugin version and verified artifact digest.**

A later selected-version change must not mutate an existing runtime instance or redirect Stop/Observe to a different version. Update switching and rollback remain separately specified.

### R11 — SDK and protocol boundary

**Recommendation: keep SDK lifecycle RPCs deferred.**

First stabilize domain, persistence, recovery, fake RuntimePort orchestration, and host behavior. Only then consider a separately versioned SDK/Protobuf protocol increment.

## Explicit non-goals

This decision review does not authorize:
- automatic startup or restart;
- executing third-party code in Core or Plugin Module processes;
- treating permission metadata as authorization;
- a concrete container/WASM/sandbox technology choice;
- arbitrary worker networking or ambient credentials;
- SDK/Protobuf lifecycle methods;
- update, rollback, uninstall, or version garbage collection.

## Acceptance criteria for the next implementation phase

After the owner accepts these decisions, implementation should proceed in this order:

1. RuntimeIntent domain model and transition invariants.
2. SQLite schema migration and transactional persistence, including Enable/Disable semantics.
3. Recovery behavior for persisted intent and runtime observation.
4. Fake RuntimePort Start/Stop orchestration with authorization, idempotency, fencing, timeout, and failure tests.
5. Host deployment threat model and supported platform matrix.
6. Concrete isolated worker, authenticated local IPC, resource enforcement, and reconciliation.

Production execution remains disabled until host isolation, authenticated IPC, resource enforcement, recovery, and end-to-end security gates are met.
