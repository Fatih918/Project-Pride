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

A provisioning-ordering issue must also be resolved. The AI Module encrypts a credential payload using a DEK that must be wrapped by the Host-owned key service before the encrypted payload can be durably stored. Requiring every key operation to have an active ownership record creates a cycle: the record cannot become active until payload creation is confirmed, but payload creation cannot complete until the DEK is wrapped.

## 2. Decision

PRIDE SHALL introduce a **Host-owned Credential Ownership Ledger** as the authoritative source for credential-to-workload ownership and authorization eligibility.

The ledger MUST be managed only by trusted Host lifecycle/control-plane code. Workload-facing credential RPCs MUST NOT create, modify, or delete ownership records.

The authorization registry becomes a runtime projection/cache of ledger state. It is not an independent source of truth. A credential grant is effective only when the ledger contains a valid active ownership record for the exact installation, workload, purpose, and credential reference.

Host MUST assign credential references before asking a Module to persist credential payloads. The Module may store and resolve payloads, but it cannot establish or transfer Host ownership by choosing or asserting a reference.

**Pending provisioning is not an authorization grant.** A narrowly scoped Host-controlled provisioning operation MAY wrap the initial DEK for the exact pending ownership record. This exception MUST NOT authorize DEK unwrapping, credential reads, credential use, or general key-service access. Normal key operations remain restricted to active ownership records.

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
| pending | Deny normal access; narrowly scoped provisioning wrap only | Host reserved the reference; Module payload creation is not yet confirmed. |
| active | Allow exact tuple | Host confirmed payload creation and committed ownership. |
| revoking | Deny immediately | Host began removal or ownership withdrawal. |
| revoked | Deny | Ownership is permanently inactive; retain a tombstone for audit and replay protection. |

Only trusted Host lifecycle code may perform transitions. Invalid transitions MUST fail closed.

### 4.1 Create and provisioning handshake

1. Host authenticates the managed workload through the Host identity boundary and resolves it to stable installation/workload identity.
2. Host generates a new opaque credential reference and a short-lived provisioning handle. Neither value is caller-selected.
3. Host commits a pending ownership record and a bounded provisioning attempt before invoking the Module.
4. The Host-internal Module integration receives the Host-assigned reference and the scoped provisioning context. The Module creates the encrypted payload using that reference.
5. The key-provider path MAY invoke a dedicated WrapForProvisioning operation. Host MUST authenticate the caller and bind the operation to the exact pending record, installation, workload, purpose, reference, and provisioning attempt.
6. The provisioning operation MUST be limited to wrapping the initial DEK for payload creation. It MUST NOT permit Unwrap, general Wrap, credential resolution, or payload reads. The operation MUST have bounded lifetime and replay/idempotency protection. Repeated requests with the same operation identity and same request content MUST be safe; reuse with different content MUST fail.
7. After the Module reports completion, Host independently calls an authenticated Module-side existence/verification operation for the exact reference. The Module response proves payload existence and the required durable-write condition only; it does not prove ownership.
8. Only after successful verification does Host transition pending to active and publish the active authorization projection. The provisioning handle is invalidated.
9. The Module MUST NOT be able to activate, grant, or change the ownership record. A Module completion message is only a trigger for Host-side verification.

If Module creation or Host verification fails, Host aborts provisioning: it invalidates the provisioning handle, keeps the record denied, transitions it through revoking, performs idempotent payload cleanup, and finalizes revoked when cleanup is confirmed. Failed cleanup remains a denied revoking tombstone for reconciliation.

### 4.2 Delete or revoke

1. Host commits revoking first. The runtime authorization projection MUST deny the tuple before payload deletion begins.
2. Host invalidates any outstanding provisioning handle for the record.
3. Host asks the owning Module lifecycle adapter to delete the payload.
4. On confirmed deletion, Host commits revoked.
5. If deletion fails or Host crashes, the record remains denied in revoking and is retried by reconciliation.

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
5. Invalidate all provisioning handles from prior Host runtime instances. Pending records from an earlier runtime MUST NOT be automatically activated. Host aborts them and performs idempotent Module payload cleanup before finalizing revoked.
6. Verify active records still have the expected Module-side payload through a narrow authenticated internal lifecycle contract.
7. Fail closed for malformed, ambiguous, unavailable, or inconsistent records. Host MUST NOT synthesize grants from Module database rows.
8. Publish credential-key service readiness only after the authorization projection is initialized and required safety checks have completed.

The Module-side check proves payload existence/availability only. It does not prove ownership and cannot create an active ledger record.

Reconciliation MUST be idempotent and safe to repeat after process crash, machine restart, or partial Module outage. It MUST preserve tombstones and revisions to prevent stale operations from resurrecting revoked ownership. A stale completion or provisioning request MUST NOT reactivate a record after abort, revoke, or a newer revision.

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
- Durable or safely reconstructable provisioning-attempt state, including expiry and replay/idempotency data. Restart MUST invalidate outstanding provisioning authority.

The runtime authorizer may cache active records for low-latency checks, but every cache update MUST follow a committed ledger transition. Startup rebuilds the cache from the ledger; the cache is never restored as an independent authority.

The implementation MUST prevent a stale reconciliation worker from reactivating a record after a newer revoke transition. Use revision-aware compare-and-swap or an equivalent serialized transaction boundary.

## 7. Module integration boundary

The AI Module remains the owner of AI credential payload format, encryption/decryption, and domain-level configuration persistence. Host owns installation/workload assignment and authorization ownership.

The integration contract MUST support Host-assigned credential references and explicit create, resolve/existence-check, replace, and delete lifecycle operations. The Module MUST NOT expose an operation that lets a workload assert arbitrary Host ownership.

The Module credential creation path MUST accept a Host-assigned reference and use a Host-provided, provisioning-scoped key-provider capability for the initial DEK wrap. In Host-managed mode, the Module MUST NOT silently generate its own ownership reference or fall back to an environment KEK. Any standalone/development mode MUST be explicit and MUST NOT be treated as production Host-managed operation.

The Host-to-Module call path MUST be authenticated and unavailable to untrusted workload callers. The Module MUST validate reference syntax and preserve existing configuration-reference integrity constraints. Host MUST independently verify the resulting payload before activating ownership.

This ADR does not require immediate migration of the AI Module legacy credential store. Production CredentialKeyService exposure and envelope migration remain blocked until the ledger, provisioning handshake, lifecycle adapter, and required recovery behavior are implemented and tested.

## 8. Security invariants

- Only Host lifecycle code can create or revoke ownership.
- A workload cannot grant itself access by submitting a credential reference.
- Credential references are opaque identifiers, not proof of ownership.
- Only active ledger records authorize normal credential operations.
- Pending permits only the narrowly scoped initial DEK wrap for its exact live provisioning attempt; it never permits unwrapping or normal credential use.
- Provisioning authority is bound to authenticated stable workload identity, exact ownership tuple, purpose, reference, and bounded attempt identity.
- Provisioning authority is invalidated on activation, abort, expiry, revocation, or Host restart.
- A Module completion claim cannot independently activate ownership.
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

**Require all operations on pending records to be denied, including initial DEK wrapping — Rejected.** This makes the required create ordering impossible when the Host owns the wrapping key. The replacement is not a general pending grant: it is a separate, narrowly scoped provisioning operation with no unwrap or read capability and no authority to activate ownership.

**Allow the Module to mark its own record active — Rejected.** Module payload persistence is evidence Host may verify, not authority to assign platform ownership.

**Automatically activate pending records after restart — Rejected.** A previous runtime's incomplete provisioning attempt is ambiguous. It is safer to invalidate its provisioning authority, clean up any orphan payload, and retain a revoked tombstone.

## 10. Implementation gates

- [ ] Define the Host-owned ledger schema, migrations, integrity checks, storage permissions, and durable provisioning-attempt representation.
- [ ] Define a versioned Host-internal credential lifecycle and provisioning contract.
- [ ] Add Host-assigned credential-reference creation to the Module integration boundary.
- [ ] Implement a dedicated provisioning-only DEK wrap operation, separate from normal active-grant Wrap/Unwrap authorization.
- [ ] Bind provisioning operations to authenticated identity, exact ownership tuple, bounded attempt, expiry, and replay/idempotency protection.
- [ ] Implement pending/active/revoking/revoked transitions with revision-aware concurrency control.
- [ ] Make the runtime authorizer a projection of committed active ledger records; do not project pending provisioning as a normal grant.
- [ ] Implement Host-side Module payload verification before activation.
- [ ] Implement idempotent startup and periodic reconciliation, including invalidation and cleanup of pending attempts after restart.
- [ ] Define backup, restore, corruption, and tombstone-retention policy.
- [ ] Add failure-injection tests for crashes between every lifecycle step.
- [ ] Add tests for stale completion, expired/replayed provisioning handles, duplicate operations, concurrent replacement, explicit sharing, and revocation ordering.
- [ ] Add Host-to-Module integration tests proving Module rows and completion claims cannot independently create grants.
- [ ] Keep production credential endpoint exposure and AI Module envelope migration disabled until all required gates pass.

## 11. Scope guardrails

This ADR does not authorize:

- A public or workload-facing grant/revoke API.
- Host authorization reads directly from AI Module SQLite as a source of ownership.
- A second independent Host or Core authorization authority.
- Automatic activation of pending records after restart without verified lifecycle completion in the same valid provisioning attempt.
- Reuse of a revoked credential reference for a new ownership lifecycle.
- General key-service access or DEK unwrapping while a record is pending.
- Production AI credential migration before durable ownership and reconciliation are implemented.
