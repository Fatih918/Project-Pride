# ADR-020 — Host-Controlled Legacy Credential Ownership Attestation

**Status:** Proposed  
**Date:** 2026-12-13  
**Category:** Platform Security / Host Architecture  
**Decision ID:** ADR-020  
**Related:** ADR-015, ADR-016, ADR-017, ADR-018; Legacy AI Credential Ownership Adoption Audit

---

## 1. Context

PR #313 adds a low-level, resumable migration primitive from legacy AI credential ciphertext to Envelope v1. It does not establish which Host workload owns each legacy credential reference.

The AI Module credential table stores an opaque reference and ciphertext. Configuration records may reference the same credential, but they do not establish a Host installation/workload owner. The Host Linux identity registry authenticates a live process and resolves it to a Host-issued logical workload; it cannot retrospectively prove who owned a legacy database row.

ADR-018 establishes that credential references are not proof of ownership, Module database contents cannot independently authorize a workload, only Host lifecycle code may create durable ownership records, and normal credential access requires an active ledger record. The repository does not yet define an administrative principal, Host operator authorization policy, or durable operator audit trail.

## 2. Decision proposal

PRIDE SHALL treat legacy credential ownership adoption as an explicit **Host administrative operation**, separate from workload provisioning and normal credential lifecycle RPCs.

The v1 model has two distinct evidence classes:

1. **Runtime workload authentication** — Host authenticates the connected process using the accepted deployment-profile mechanism and resolves it to a stable Host-issued workload principal. This proves which workload is currently connected.
2. **Administrative ownership attestation** — an authorized local Host operator explicitly approves a reviewed mapping from a legacy credential/configuration inventory to one stable Host workload principal. This records an accountable administrative assertion; it does not claim cryptographic proof of historical ownership.

Neither evidence class substitutes for the other. A workload process cannot approve its own ownership mapping. An operator approval does not authenticate a workload process for subsequent credential RPCs.

Host MUST NOT infer historical ownership from an opaque credential reference, its format, the workload currently making an RPC, Module inventory alone, configuration-to-credential references alone, or caller-supplied owner IDs.

## 3. Administrative authorization boundary

### 3.1 Host-owned operator authorization

The canonical Host SHALL own an administrative authorization port for consequential local operations, including legacy credential adoption.

The port MUST return an authenticated operator principal derived from the operating-system peer/session, not from a caller-provided username, UID, role, or request field.

Authorization policy MUST be evaluated by Host before any adoption intent or ownership record is written. It must distinguish at least:
- authenticated local operator;
- operator authorized to inspect migration inventory;
- operator authorized to approve ownership adoption.

Authentication and authorization are separate checks. A locally authenticated OS user is not automatically authorized to adopt credentials.

### 3.2 Initial Linux systemd profile

For the Linux systemd profile, the proposed administrative interface is a Host-owned local IPC/command boundary:
- peer identity is derived from kernel-authenticated local process credentials;
- Host validates the caller against a Host-owned administrative policy;
- the endpoint is not exposed on public or general-purpose TCP;
- endpoint, policy, and audit storage are protected by the Host security boundary;
- authorization fails closed if peer identity or policy integrity cannot be established.

This ADR does not yet select polkit, a group-based policy, or a root-owned UID allowlist. That choice requires a deployment-profile decision and adversarial implementation tests. No Windows, macOS, or desktop operator-authentication support is implied.

### 3.3 Workload interfaces are excluded

Operator inspection, approval, adoption, and override operations MUST NOT be exposed through workload-facing identity, credential-key, or Module lifecycle RPCs.

The official terminal interface may later act as an administrative client, but it is not itself the authority. Host authenticates and authorizes the operator independently of the UI.

## 4. Ownership attestation record

An approved adoption intent SHOULD persist:
- immutable adoption intent ID;
- legacy credential reference/inventory item identifier;
- exact Host installation ID, workload ID, and purpose being attested;
- authenticated operator principal;
- approval timestamp and Host instance/generation;
- canonical digest of the reviewed inventory and mapping;
- evidence classification, initially `operator_attestation`;
- approval policy/version;
- lifecycle state and monotonic revision;
- non-secret outcome and recovery metadata.

The record MUST NOT contain plaintext credentials, DEKs, KEKs, wrapped DEKs, bearer approval tokens, or raw credential payloads.

The audit record MUST distinguish the asserted owner, attesting operator, evidence type, and independent verification result. An operator assertion MUST NOT be labeled as independently verified historical ownership.

## 5. Inventory and approval semantics

The AI Module may provide a read-only inventory of credential references and configuration-reference relationships. This inventory is descriptive only.

Before approval, Host must present a deterministic preview containing each legacy credential reference, all known configuration references to it, proposed installation/workload/purpose mapping, ambiguity/shared-reference conditions, and the exact inventory digest to be approved.

Approval MUST bind to the exact inventory digest and exact mapping. If either changes after preview, approval is invalid and the operator must review a new preview.

A Module response cannot approve, attest, or alter the mapping. It may only provide inventory/payload facts for Host to evaluate.

## 6. Default ownership and sharing policy proposal

For the first adoption implementation, one legacy credential reference MUST map to exactly one installation/workload/purpose tuple.

Multiple configurations referencing the same credential are permitted only when those configurations are independently established to belong to that same workload.

If inventory indicates that a single legacy credential is shared across different workloads, adoption MUST stop for that reference. The operator must resolve the ambiguity through a separately reviewed migration that creates independent Host-assigned credential references and payloads. The system MUST NOT create multiple workload grants for the same legacy payload by default.

Cross-workload sharing requires a separate explicit policy and security review; it is not enabled by this ADR.

## 7. Relationship to the credential ownership ledger

Administrative approval is not itself a credential grant.

An approved attestation MAY authorize Host lifecycle code to begin a separate durable adoption workflow. That workflow MUST:
- bind the approval digest to one exact adoption intent and target ownership tuple;
- use Host-generated new credential references for adopted records;
- keep normal Wrap/Unwrap denied until the new payload is independently verified and the ledger record is active;
- use explicit, revisioned states and idempotent recovery;
- prevent replay or reuse of approval for another reference, workload, or purpose;
- retain a redacted audit trail of approval, execution, failure, and final outcome.

The existing provisioning handle is scoped to new-credential provisioning and MUST NOT be repurposed as an administrative approval token.

The precise adoption saga, including reference replacement/copy semantics, remains a separate decision. No implementation may weaken ADR-018's Host-assigned reference and active-grant requirements by assumption.

## 8. Audit, retention, and recovery

Every inspection, preview, approval, rejection, cancellation, execution, and recovery action SHOULD produce a durable redacted audit event.

Events MUST include enough non-secret information to correlate operator principal, adoption intent, inventory/mapping digest, target workload tuple, action/result, timestamp, and Host generation.

Events MUST NOT include secret values, raw bearer handles, DEKs, KEKs, wrapped key material, or plaintext credential payloads.

The audit store must be Host-owned and protected against modification by workloads. Retention, export, backup, and tamper-evidence requirements must be defined before production adoption. This ADR does not claim a tamper-proof or externally anchored audit log.

A Host restart or interrupted operation must not silently approve or activate an adoption. Recovery must revalidate the durable intent, approval digest, current ledger state, and Module payload state. Ambiguous or corrupted records fail closed and require explicit administrative recovery.

## 9. Alternatives considered

- **Adopt based on the authenticated workload making the request — Rejected.** Process authentication proves the current caller, not historical ownership of every legacy row.
- **Trust Module inventory — Rejected.** The Module can describe rows and configuration references but does not own Host workload identity or authorization.
- **Accept caller-supplied owner IDs — Rejected.** IDs are claims unless bound to authenticated Host state and authorized administrative approval.
- **Automatically grant all discovered references — Rejected.** This turns opaque references into durable authorization without review and bypasses ADR-018.
- **Treat operator approval as cryptographic proof — Rejected.** It is an accountable migration attestation, not proof that historical ownership was cryptographically recorded.

## 10. Implementation gates

No adoption RPC, CLI, or production migration workflow is authorized until:
- [ ] Linux systemd operator authentication/authorization mechanism is selected.
- [ ] Host administrative authorization port and principal model are defined.
- [ ] Protected operator policy source and policy-update procedure are defined.
- [ ] Inventory schema and canonical digest rules are defined.
- [ ] Durable adoption intent and audit schemas are defined.
- [ ] Shared refs, ambiguous configurations, and missing inventory conflict handling are defined.
- [ ] Reference replacement/copy semantics and crash-recoverable adoption saga are decided.
- [ ] Backup, restore, audit retention, and operator recovery procedures are defined.
- [ ] Adversarial tests prove workload callers cannot approve or modify adoption.
- [ ] E2E tests cover stale inventory, changed mapping, unauthorized operator, replay, restart, partial failure, and audit redaction.

## 11. Scope guardrails

This ADR does not authorize a public or workload-facing operator API, ownership inference from Module rows, automatic grants from migration inventory, cross-workload sharing of legacy payloads, reuse of provisioning handles as approval, production execution of PR #313 migration, or a concrete polkit/UID/group backend before the Linux profile decision is accepted. It makes no Windows, macOS, or desktop support claim.

## 12. Consequences

If accepted, this design creates an accountable and auditable path for an operator to authorize a legacy ownership mapping without pretending that current process identity or Module metadata proves historical ownership.

It also introduces explicit administrative policy, audit storage, inventory review, and recovery requirements. These are intentional prerequisites, not optional migration conveniences.
