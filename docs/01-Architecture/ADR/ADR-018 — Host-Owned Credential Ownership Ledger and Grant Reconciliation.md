# ADR-018 — Host-Owned Credential Ownership Ledger and Grant Reconciliation

**Status:** Proposed  
**Date:** 2026-12-13  
**Category:** Platform Security / Host Architecture  
**Decision ID:** ADR-018  
**Related:** ADR-015, ADR-016, ADR-017

---

## 1. Context

The Host credential-key service authorizes an exact tuple of installation, workload, purpose, and credential reference. Its current authorization registry is in-memory and intentionally fails closed after restart.

The AI Module currently stores credential payloads and configuration references in SQLite. Its configuration service creates credentials, associates them with configurations, rotates references, and deletes credentials subject to reference checks. Credential references are opaque and do not encode an owner.

The AI Module database is a domain persistence store, not a Host-owned authority for deciding which workload is entitled to use a credential. Persisting the current grant map without defining the trusted source of ownership would make unverified grants durable. Reading Module database rows as authorization evidence would invert the ownership boundary established by ADR-015 through ADR-017.

## 2. Decision

PRIDE SHALL introduce a **Host-owned Credential Ownership Ledger** as the authoritative source for credential-to-workload ownership and authorization eligibility.

The ledger MUST be managed only by trusted Host lifecycle/control-plane code. Workload-facing credential RPCs MUST NOT create, modify, or delete ownership records.

The authorization registry becomes a runtime projection/cache of ledger state. It is not an independent source of truth. A credential grant is effective only when the ledger contains a valid active ownership record for the exact installation, workload, purpose, and credential reference.

Host MUST assign credential references before asking a Module to persist credential payloads. The Module may store and resolve payloads, but it cannot establish or transfer Host ownership by choosing or asserting a reference.

## 3. Ownership record

The minimum logical record contains:

- Stable installation ID.
- Stable Host-assigned workload ID.
- Registered credential purpose; initially AI_CREDENTIAL_STORAGE.
- Opaque Host-generated credential reference.
- Lifecycle state.
- Monotonically increasing revision.
- Host-controlled creation and update timestamps.
- Optional non-secret provenance identifying the Host lifecycle operation.

The ledger MUST enforce uniqueness for the exact ownership tuple. A credential may be shared with multiple workloads only through multiple explicit ownership records. Sharing MUST NOT be inferred from a matching reference, configuration row, or caller-supplied claim.

Process registration IDs, PIDs, UIDs, GIDs, cgroup paths, and certificate instances MUST NOT be stored as durable ownership identity. They are ephemeral runtime evidence used to authenticate a live process and resolve it to stable installation/workload identity.

The ledger MUST NOT store credential plaintext, DEKs, KEKs, wrapping nonces, wrapped DEKs, or other secret payload material.

## 4. Lifecycle state machine

| State | Authorization effect | Meaning |
|---|---|---|
| pending | Deny | Host reserved the reference; Module payload creation is not confirmed. |
| active | Allow exact tuple | Host confirmed payload creation and committed ownership. |
| revoking | Deny immediately | Host began removal or ownership withdrawal. |
| revoked | Deny | Ownership is permanently inactive; retain a tombstone for audit and replay protection. |

Only trusted Host lifecycle code may perform transitions. Invalid transitions MUST fail closed.

### 4.1 Create

1. Host authenticates the managed workload through the Host identity boundary.
2. Host generates a new opaque credential reference.
3. Host commits a pending ownership record before invoking the Module.
4. Host invokes a narrow Module credential operation using the Host-assigned reference.
5. After the Module confirms durable payload creation, Host changes the ledger record to active.
6. Only active records are projected into the runtime authorizer.

If Module creation fails, Host retains or transitions the record to a terminal denied state and performs bounded cleanup. Failed cleanup is recorded as an orphan requiring reconciliation; it MUST NOT produce an active grant.

### 4.2 Delete or revoke

1. Host commits revoking first. The runtime authorization projection MUST deny the tuple before payload deletion begins.
2. Host asks the owning Module lifecycle adapter to delete the payload.
3. On confirmed deletion, Host commits revoked.
4. If deletion fails or Host crashes, the record remains denied in revoking and is retried by reconciliation.

Revocation MUST NOT depend on successful payload deletion. Access is withdrawn first.

### 4.3 Rotation or replacement

A replacement credential receives a new Host-generated reference and follows the create flow. The owning resource is switched using a compare-and-swap lifecycle operation. The previous reference remains authorized only while an explicit active ownership record still exists. It moves to revoking and then revoked after the replacement is committed and no owner requires the old reference.

The implementation MUST define crash behavior at every step. It MUST NOT revoke the old credential before the replacement is durably usable where that would destroy the only working configuration.

## 5. Startup and reconciliation

At startup, Host MUST:

1. Load the ledger from Host-owned durable storage.
2. Validate schema version, record integrity, supported purpose, lifecycle states, and revision invariants.
3. Build the runtime authorization projection from active records only.
4. Treat pending and revoking records as denied and schedule reconciliation.
5. Verify active records still have the expected Module-side payload through a narrow authenticated internal lifecycle contract.
6. Fail closed for malformed, ambiguous, unavailable, or inconsistent records. Host MUST NOT synthesize grants from Module database rows.
7. Publish credential-key service readiness only after the authorization projection is initialized and required safety checks have completed.

The Module-side check proves payload existence/availability only. It does not prove ownership and cannot create an active ledger record.

Reconciliation MUST be idempotent and safe to repeat after process crash, machine restart, or partial Module outage. It MUST preserve tombstones and revisions to prevent stale operations from resurrecting revoked ownership.

## 6. Persistence and transaction semantics

The ledger is Host-owned data and MUST live within the Host persistence/security boundary, separate from the AI Module domain database and filesystem ownership boundary.

The initial implementation MAY use SQLite, provided it defines:

- Host-only directory and file permissions.
- Atomic state transitions and revision checks.
- Durable commit semantics appropriate to the deployment profile.
- Database integrity and schema migration behavior.
- Concurrency behavior for duplicate create, delete, rotation, and reconciliation.
- Backup/restore requirements and corruption handling.
- Audit provenance without secret material.

The runtime authorizer may cache active records for low-latency checks, but every cache update MUST follow a committed ledger transition. Startup rebuilds the cache from the ledger; the cache is never restored as an independent authority.

The implementation MUST prevent a stale reconciliation worker from reactivating a record after a newer revoke transition. Use revision-aware compare-and-swap or an equivalent serialized transaction boundary.

## 7. Module integration boundary

The AI Module remains the owner of AI credential payload format, encryption/decryption, and domain-level configuration persistence. Host owns installation/workload assignment and authorization ownership.

The integration contract MUST support Host-assigned credential references and explicit create, resolve/existence-check, replace, and delete lifecycle operations. The Module MUST NOT expose an operation that lets a workload assert arbitrary Host ownership.

The Host-to-Module call path MUST be authenticated and unavailable to untrusted workload callers. The Module MUST validate reference syntax and preserve existing configuration-reference integrity constraints.

This ADR does not require immediate migration of the AI Module legacy credential store. Production CredentialKeyService exposure and envelope migration remain blocked until the ledger and lifecycle adapter are implemented and tested.

## 8. Security invariants

- Only Host lifecycle code can create or revoke ownership.
- A workload cannot grant itself access by submitting a credential reference.
- Credential references are opaque identifiers, not proof of ownership.
- Only active ledger records authorize.
- Revocation is committed before payload deletion.
- Process identity is re-authenticated for every RPC and is not confused with durable workload ownership.
- Module database contents never independently authorize a workload.
- Host restart never broadens access; missing or invalid ledger state denies access.
- Multiple-workload sharing requires one explicit ownership record per workload.
- No secret payload or cryptographic key material is stored in the ledger.

## 9. Alternatives considered

**Persist the current in-memory grant map directly — Rejected.** It makes grants durable without defining who is entitled to create them, how ownership changes, or how crash recovery and deletion work.

**Treat AI Module SQLite rows as the ownership authority — Rejected.** The Module owns domain payload/configuration persistence, not platform workload identity or Host authorization. Opaque references and configuration associations do not establish Host-level workload ownership.

**Derive ownership from credential reference format — Rejected.** References are intentionally opaque and carry no trusted installation/workload identity.

**Expose grant/revoke RPCs to workloads — Rejected.** A caller-controlled grant API would allow a workload to authorize itself or another workload.

**Require manual re-grant after every restart — Rejected as a production lifecycle.** It is safe as a temporary fail-closed implementation, but does not provide durable platform operation or deterministic recovery.

## 10. Implementation gates

- [ ] Define the Host-owned ledger schema, migrations, integrity checks, and storage permissions.
- [ ] Define a versioned Host-internal credential lifecycle contract.
- [ ] Add Host-assigned credential-reference creation to the Module integration boundary.
- [ ] Implement pending/active/revoking/revoked transitions with revision-aware concurrency control.
- [ ] Make the runtime authorizer a projection of committed active ledger records.
- [ ] Implement idempotent startup and periodic reconciliation.
- [ ] Define backup, restore, corruption, and tombstone-retention policy.
- [ ] Add failure-injection tests for crashes between every lifecycle step.
- [ ] Add tests for stale reconciliation, duplicate operations, concurrent replacement, explicit sharing, and revocation ordering.
- [ ] Add Host-to-Module integration tests proving Module rows cannot independently create grants.
- [ ] Keep production credential endpoint exposure and AI Module envelope migration disabled until all required gates pass.

## 11. Scope guardrails

This ADR does not authorize:

- A public or workload-facing grant/revoke API.
- Host authorization reads directly from AI Module SQLite as a source of ownership.
- A second independent Host or Core authorization authority.
- Automatic activation of pending records after restart without verified lifecycle completion.
- Reuse of a revoked credential reference for a new ownership lifecycle.
- Production AI credential migration before durable ownership and reconciliation are implemented.

The implementation MUST preserve ADR-015 single canonical Host ownership and ADR-017 separation between key custody and credential ownership.
