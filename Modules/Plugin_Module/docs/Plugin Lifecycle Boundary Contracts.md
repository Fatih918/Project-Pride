# Plugin Lifecycle Boundary Contracts

**Status:** Accepted boundary specification
**Document ID:** PLR-BND-0001
**Decision authority:** PLR-ADR-0001 and PLR-DOM-0001
**Scope:** SDK-neutral contracts between Plugin Module, Core authorization, lifecycle persistence, and the isolated-runtime boundary
**Out of scope:** Concrete Core adapter, database schema, runtime technology, process supervision, SDK RPCs

## 1. Purpose

This document translates the accepted lifecycle domain model into explicit integration boundaries. It is a contract for subsequent implementation, not evidence that the ports or adapters already exist.

The boundaries are:

1. Plugin Module application service → Core authorization through `AuthorizationPort`.
2. Plugin Module application service → durable lifecycle state through `LifecycleRepository`.
3. Plugin Module runtime application service → host-managed execution environment through the implemented SDK-neutral `RuntimePort` interface.

All contracts are SDK-neutral. No generated Protobuf, gRPC, Marketplace, or concrete runtime SDK types may cross these boundaries.

## 2. Trust and ownership

| Concern | Owner | Contract |
|---|---|---|
| Plugin lifecycle invariants | Plugin Module | Validates commands and state transitions |
| Caller authentication and principal provenance | Host/Core | Supplies authenticated caller context; caller identity is not trusted from request payload |
| Authorization policy and decision | Core | Sole authority; deny by default |
| Lifecycle persistence and idempotency | Plugin Module repository adapter | Durable, transactional, cross-process safe |
| Runtime isolation and process supervision | Host/runtime adapter | Executes no untrusted code in Core process |
| SDK transport and DTO mapping | SDK adapter | Remains transport-only and discovery-only for now |

The Module may validate a Core decision's structural completeness and binding to the request. It must not reinterpret policy, synthesize an allow decision, or treat Marketplace permission metadata as a grant.

## 3. AuthorizationPort

### 3.1 Responsibility

`AuthorizationPort` asks Core whether one authenticated principal may perform one lifecycle action against one exact immutable Plugin version.

It is a synchronous decision boundary for Enable, Disable, Start, and Stop commands. It does not authenticate users, store policy, issue long-lived grants, or own credentials.

### 3.2 Request contract

The conceptual SDK-neutral request contains:

| Field | Requirement |
|---|---|
| `RequestID` | Required; same durable lifecycle operation ID |
| `PrincipalID` | Required; injected from trusted host authentication context, never accepted as authoritative caller input |
| `Action` | Required; `plugin.enable`, `plugin.disable`, `plugin.start`, or `plugin.stop` |
| `PluginID` | Required; canonical Module Plugin identity |
| `PluginVersion` | Required; exact selected immutable version for Start/administrative actions, or exact active runtime version for Stop |
| `PermissionIDs` | Verified platform metadata for that exact version; copied defensively |
| `Context` | Trusted host/Core request context; not arbitrary caller-supplied policy attributes |

The host must bind `PrincipalID` and `Context` to the authenticated request. If the host cannot establish a trusted principal, the operation is denied before the Module calls the port.

### 3.3 Decision contract

A successful call returns a structured decision:

| Field | Requirement |
|---|---|
| `Allowed` | Explicit boolean; false is a denial |
| `DecisionID` | Non-empty opaque audit reference |
| `PolicyRevision` | Non-empty policy revision/reference used by Core |
| `EvaluatedAt` | Non-zero timestamp |
| `ReasonCode` | Optional bounded safe code; never raw policy text |

A transport or policy-evaluation error is not an allow or a denial. It is an indeterminate authorization outcome and must fail closed. An empty or malformed decision also fails closed.

A decision is operation-scoped. It must not be cached or reused for another operation, Plugin, version, principal, or action. The Module persists only safe audit references and decision metadata needed for the operation journal; it never persists credentials or raw policy internals.

### 3.4 No-op authorization

The application service must apply one explicit host policy consistently to already-satisfied Enable/Disable requests:

- **Default contract:** authorize before recording a successful no-op, so an unauthorized caller cannot use idempotency to probe protected Plugin state.
- A host may later choose a different no-op disclosure policy only through an explicit Core policy decision; the Module must not silently bypass authorization because the desired state already matches.

### 3.5 Illustrative Go boundary

The following is a shape guide, not a committed Go API:

```go
type AuthorizationPort interface {
    AuthorizeLifecycle(
        ctx context.Context,
        request AuthorizationRequest,
    ) (AuthorizationDecision, error)
}
```

The concrete request and decision types belong to a future SDK-neutral lifecycle package. The Core adapter implements this port outside the Module's domain package. No Core policy package is imported by the Plugin domain.

## 4. LifecycleRepository

### 4.1 Responsibility

The repository persists desired administrative state, runtime observations, lifecycle operations, idempotency identity, and per-Plugin serialization metadata.

It is separate from `installation.Repository`. It must not mutate installation journal phases or installed artifact contents. It also persists runtime-instance identity separately from lifecycle observation; the identity is evidence for exact targeting, not proof of process liveness.

### 4.2 Conceptual records

**LifecycleRecord**

- PluginID;
- desired state (`ENABLED` or `DISABLED`);
- observed runtime state (`UNKNOWN`, `STOPPED`, `STARTING`, `RUNNING`, `STOPPING`, `FAILED`);
- durable runtime intent (`STOPPED` or `STARTED`);
- selected installed version identity;
- monotonically increasing record revision;
- created/updated timestamps.

**LifecycleOperation**

- operation/request ID;
- immutable request fingerprint (principal scope, PluginID, version, action);
- PluginID and exact version;
- action;
- phase;
- target desired state;
- authorization decision audit reference and policy revision, when authorized;
- bounded failure code;
- for Start/Stop, bounded host-generated runtime instance ID and verified SHA-256 artifact digest;
- created/updated timestamps.

Do not persist bearer tokens, secrets, raw authorization policy, raw Plugin output, stack traces, or unbounded caller-controlled text.

### 4.3 Required atomic operations

The repository contract must provide equivalent guarantees to these operations:

1. **Reserve operation** — atomically checks idempotency identity and acquires a per-Plugin operation lease. It creates the `REQUESTED` record or returns the existing operation.
2. **Record authorization** — advances the matching operation from `REQUESTED` to `AUTHORIZED`, bound to the active lease/fencing token and authorization decision reference.
3. **Begin apply** — advances `AUTHORIZED` to `APPLYING` under the same active fencing token.
4. **Commit desired state** — atomically updates desired state/revision and advances the operation to `SUCCEEDED`. This is one storage transaction.
5. **Commit runtime state** — atomically updates runtime intent/observation, creates or removes the exact runtime-instance record, and advances Start/Stop to `SUCCEEDED`.
6. **Mark recovery required** — records an ambiguous external outcome without pretending it failed or succeeded.
7. **Fail operation** — records a bounded terminal failure where the outcome is known and no desired-state mutation was committed.
8. **Recover operations** — lists non-terminal operations and reconciles them using explicit recovery rules; it must not guess about an external runtime side effect.

The implementation may use different method names, but it must preserve these atomicity and isolation guarantees.

### 4.4 Idempotency behavior

- Same operation ID and same immutable request fingerprint: return the existing operation/outcome; never execute it twice.
- Same operation ID with a different principal scope, Plugin, version, or action: return an operation-ID conflict.
- A duplicate request while the original operation is active must not run concurrently. Return a typed in-progress result or the current operation representation.
- A new operation ID for a state already satisfied may be recorded as an authorized successful no-op.
- Idempotency records must remain available for a documented retention period. They must not be deleted while an operation is non-terminal.

### 4.5 Cross-process per-Plugin serialization

A process-local mutex is insufficient. The repository adapter must enforce a durable per-Plugin lease or equivalent database-backed serialization mechanism across host processes.

The lease contract requires:
- one active mutating lifecycle operation per Plugin;
- a monotonically increasing fencing token on each new lease acquisition;
- lease expiry and renewal semantics based on a trusted repository clock;
- every state-changing repository method validates the current fencing token;
- an expired/stale worker cannot commit after another worker acquires a newer lease;
- cancellation and lease loss stop further work;
- lease release is idempotent and cannot release a newer owner's lease.

The authorization call is made outside a database transaction to avoid holding database locks across network I/O, but while the operation lease is held. If the lease expires during authorization, the subsequent fenced `RecordAuthorization` must fail and the worker must not apply the transition. The authorization decision is discarded for mutation purposes; a retry obtains a new operation/authorization path.

### 4.6 Transactional commit invariant

The desired-state update and lifecycle operation transition to `SUCCEEDED` must commit atomically. There must be no observable state where the desired state changed but the journal still appears safely retryable, or vice versa.

If the chosen persistence engine cannot guarantee this transaction, implementation must introduce a separately reviewed recovery protocol before shipping. Do not approximate atomicity with two independent writes.

## 5. RuntimePort

### 5.1 Scope and status

The accepted architecture requires a narrow runtime boundary and targets out-of-process isolation. It does not select process, container, WASM, or another concrete runtime.

The SDK-neutral RuntimePort interface and Start/Stop application orchestration are implemented. The startup reconciliation coordinator re-observes persisted runtime identities before discovery is exposed. No concrete worker/process adapter is included, and production execution remains disabled until host isolation, authenticated IPC, resource enforcement, and process supervision are implemented.

### 5.2 Responsibility

A future RuntimePort is responsible for controlled interaction with an isolated runtime adapter:

- start an exact PluginID/version/digest instance;
- gracefully stop an exact runtime instance;
- force-terminate that exact instance after a bounded graceful-stop timeout;
- observe an exact runtime instance;
- return opaque runtime instance identity and bounded status;
- propagate context cancellation and deadlines.

It must not decide whether the caller is authorized, select a Plugin version, mutate lifecycle desired state, or access the Module repository.

### 5.3 Request identity

Every runtime request must bind:
- a unique operation/request ID;
- PluginID;
- exact immutable installed version;
- opaque artifact reference resolved by trusted host composition;
- runtime configuration reference, not raw credentials in the request;
- host-enforced resource/isolation profile reference.

The runtime adapter must reject mismatched Plugin/version/artifact identity. It must not resolve "latest" or follow mutable Manifest URLs.

### 5.4 Result and health semantics

A Start result is treated as `RUNNING` only when the adapter confirms authenticated readiness for the exact requested instance identity. The application service persists the host-generated instance ID and artifact digest before calling Start, then commits `STARTED`/`RUNNING` only after validating the exact returned identity.

A Stop result is treated as `STOPPED` only when the adapter confirms termination. The application service attempts graceful Stop and invokes bounded Terminate only after a stop timeout. Timeout, lost contact, mismatched identity, or a failed post-side-effect commit yields `RECOVERY_REQUIRED`, not a fabricated stopped result.

Health inspection returns bounded structured status and safe failure codes. Plugin-controlled strings, logs, and output are untrusted and must be size-limited and redacted before persistence or exposure.

### 5.5 Isolation and resource controls

The host/runtime adapter, not the Plugin Module domain, enforces the selected isolation technology and resource limits. At minimum, the eventual runtime decision must cover:
- process identity and lifecycle supervision;
- filesystem and network access policy;
- CPU, memory, process-count, and execution-time limits;
- secret delivery and revocation without exposing secrets to the SDK;
- stdout/stderr and IPC message size limits;
- termination behavior and orphan-process reconciliation;
- runtime adapter authentication and protocol versioning.

No untrusted Plugin code may execute inside the PRIDE Core process. No Go `plugin` package integration is implied.

### 5.6 Illustrative Go boundary

The future API may have operations equivalent to:

```go
type RuntimePort interface {
    Start(ctx context.Context, request RuntimeStartRequest) (RuntimeInstance, error)
    Stop(ctx context.Context, request RuntimeStopRequest) (RuntimeObservation, error)
    Terminate(ctx context.Context, request RuntimeTerminateRequest) (RuntimeObservation, error)
    Observe(ctx context.Context, request RuntimeObserveRequest) (RuntimeObservation, error)
}
```

These names and DTOs are illustrative until a concrete runtime protocol and its failure semantics are separately accepted.

## 6. Startup runtime reconciliation

The host must run runtime reconciliation after installation and lifecycle-journal recovery, and before publishing discovery or exposing lifecycle mutation services. `startup.InitializeWithRuntime` is the fail-closed composition entry point.

The reconciler:
- lists persisted runtime identities in deterministic Plugin-ID order, with a bounded maximum of 1,000 instances per startup;
- verifies each persisted SHA-256 identity still matches the immutable installed-version record;
- asks RuntimePort to observe the exact identity under a bounded timeout; it never starts, stops, or terminates a worker;
- persists `RUNNING` only after the host adapter confirms that exact instance;
- on confirmed `STOPPED`, atomically records `STOPPED`, resets runtime intent to `STOPPED`, and deletes the stale runtime identity;
- persists ambiguous observations (`UNKNOWN`, `STARTING`, `STOPPING`, `FAILED`) but fails startup closed, retaining the identity for explicit recovery;
- persists `UNKNOWN` on observation errors/timeouts and fails startup closed.

A persisted instance ID is not proof that a process survived restart. The RuntimePort adapter must re-establish trust in the exact identity; it must not rely on a stale in-memory process handle or PID alone. The reconciler must never infer a successful stop from a missing process handle, and must never auto-restart a worker. `RUNNING` observation does not override administrative desired state or grant authorization.
## 7. Error taxonomy

Adapters and application services expose typed, bounded categories. The following names are conceptual and may be mapped to the Module's established error conventions:

| Category | Meaning | Retry guidance |
|---|---|---|
| `AUTHORIZATION_DENIED` | Core explicitly denied the operation | Do not retry unchanged |
| `AUTHORIZATION_UNAVAILABLE` | No trustworthy decision could be obtained | Retry only as a new attempt under host policy |
| `OPERATION_ID_CONFLICT` | Same ID reused with different immutable request identity | Caller must use a new ID |
| `OPERATION_IN_PROGRESS` | Same request is already active | Observe existing operation; do not execute again |
| `PLUGIN_OPERATION_CONFLICT` | Another mutating operation owns the Plugin lease | Bounded retry/backoff |
| `PLUGIN_NOT_FOUND` | Plugin aggregate is absent | Do not retry unchanged |
| `VERSION_NOT_FOUND` | Exact installed version is absent | Do not silently choose another version |
| `VERSION_NOT_SELECTED` | Target version is not selected | Requires explicit selection workflow |
| `LIFECYCLE_NOT_READY` | Installation/startup recovery is unresolved | Retry after readiness is restored |
| `LEASE_LOST` | Worker lost its fencing lease | Abort; never commit with stale token |
| `PERSISTENCE_FAILURE` | Durable operation/state could not be committed | Reconcile by operation ID before retry |
| `RUNTIME_UNAVAILABLE` | Future runtime adapter unavailable | Host policy; no unbounded restart |
| `RUNTIME_OUTCOME_UNKNOWN` | External runtime outcome cannot be established | Reconcile; do not assume stopped/running |
| `RECOVERY_REQUIRED` | Safe outcome cannot be inferred | Operator/host recovery path |

Underlying errors may be retained in restricted diagnostics only if redacted and bounded. Public SDK/API responses must not expose raw errors, credentials, filesystem paths, stack traces, or Plugin-controlled messages.

## 8. Lifecycle operation protocol

The administrative Enable/Disable application flow is:

1. Host authenticates caller and supplies trusted principal context.
2. Module validates PluginID, exact selected version, command, and request ID.
3. Repository reserves the operation and acquires the per-Plugin lease/fencing token.
4. Module loads verified permission metadata for the exact immutable version.
5. Module calls Core AuthorizationPort outside a database transaction while retaining the lease.
6. Repository records the decision under the current fencing token. Denial or indeterminate authorization fails closed.
7. Repository marks the operation `APPLYING`.
8. Repository atomically commits desired state, record revision, and `SUCCEEDED` journal outcome.
9. Module returns the durable operation result and releases the lease.

Enable does not start a process. Disable revokes runtime intent but preserves a running observation and its identity until an explicit Stop/reconciliation confirms termination.

The explicit Start/Stop flow is:

1. Host authenticates the caller and supplies trusted principal context.
2. Module resolves the exact verified immutable runtime target and obtains a host-generated instance ID for Start, or reads the exact persisted identity for Stop.
3. Repository reserves the operation and existing per-Plugin lease/fencing token. Start identity is persisted in the operation row before any external side effect; Stop binds its exact identity under the lease.
4. Module obtains fresh Core authorization for the exact Plugin/version/action and verified permission metadata.
5. Repository records authorization and marks the operation `APPLYING` under the current fencing token.
6. Module invokes RuntimePort. Start requires authenticated readiness for the exact identity. Stop tries graceful shutdown and uses bounded forced termination after timeout.
7. Repository atomically commits runtime intent/observation, runtime-instance identity creation/deletion, and operation `SUCCEEDED`.
8. Ambiguous external outcomes or failed post-side-effect commits become `RECOVERY_REQUIRED`; the same operation ID is never used to blindly repeat the side effect.

## 9. Crash and retry rules

| Crash point | Durable evidence | Required behavior |
|---|---|---|
| Before operation reservation | No operation record | New request may proceed |
| After `REQUESTED`, before authorization | Request and lease/journal state | Lease expires; recovery marks/reconciles without applying; retry must obtain a fresh authorization |
| During authorization | No trusted decision persisted | Treat as indeterminate; do not apply |
| After authorization, before apply | Authorized operation record | Revalidate operation lease and authorization freshness policy before apply; if uncertain, require a new authorization |
| During atomic desired-state/runtime-state commit | Transaction either committed or rolled back | Read operation by ID; return success if committed. If a runtime side effect already occurred but commit did not, mark/reconcile `RECOVERY_REQUIRED`; never repeat blindly |
| After `SUCCEEDED` | Terminal durable result | Return stored result for same request ID
| After RuntimePort side effect, before state commit | Operation identity and phase `APPLYING` remain durable | Recovery must inspect/reconcile exact instance identity; never infer outcome from the operation phase |

A host restart invalidates process-local ownership. Any lease held by the previous process is reclaimed only after expiry or safe lease fencing. Recovery must never use a stale fencing token.

## 10. Startup and readiness

- Installation recovery and its cross-process lock remain the first existing startup gate.
- Lifecycle journal recovery must complete before lifecycle commands are accepted.
- Runtime instance IDs persisted before a host restart are not proof that the worker survived. Startup runtime reconciliation must invalidate stale handles, set observations to `UNKNOWN`, and establish actual state before Start/Stop readiness is exposed.
- Automatic restart remains disabled by default; a persisted `STARTED` intent requires fresh Core authorization and an explicit host policy decision before launching a new instance.
- Runtime readiness is a separate condition and is not required for discovery-only readiness.
- If RuntimePort is absent, discovery and initial administrative Enable/Disable may be available only if host policy explicitly permits; the system must not claim runtime execution readiness.
- A stale runtime observation is reconciled to `UNKNOWN` until a future adapter confirms its state.
- A failure to reconcile a non-terminal lifecycle operation blocks lifecycle mutations for the affected Plugin; host readiness policy may choose to block the lifecycle subsystem entirely.

## 11. Implementation gates

Before production runtime enablement, complete:
1. Production Core AuthorizationPort adapter and trusted caller/principal context.
2. Startup runtime reconciliation and stale-handle invalidation.
3. Concrete worker/process adapter and supported platform matrix.
4. Authenticated local IPC, artifact-handle delivery, isolation profile, resource limits, and process supervision.
5. Crash-window and end-to-end security tests against the real host runtime.
6. Host composition and lifecycle readiness integration.
7. SDK lifecycle RPCs, only after host behavior is stable.

This document authorizes boundary design, not runtime execution or production authorization. Any implementation must preserve the accepted ADR and domain contract.
