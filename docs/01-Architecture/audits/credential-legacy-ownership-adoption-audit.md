# Legacy AI Credential Ownership Adoption — Repository Audit

**Status:** Audit / implementation blocked  
**Date:** 2026-12-13  
**Scope:** Existing AI Module credential rows and the Host-owned credential lifecycle  
**Related:** ADR-015, ADR-016, ADR-017, ADR-018; PRs #300–#313

## 1. Executive finding

The repository does not currently contain a trustworthy source that maps each legacy AI Module credential reference to exactly one installation/workload owner.

Therefore, Host ownership adoption MUST NOT be implemented as a bulk import of credential references, a caller-supplied mapping accepted without independent verification, or an automatic grant based on AI Module database contents.

This is a security boundary, not a missing convenience API. Granting a legacy reference to the wrong workload would turn an opaque storage identifier into durable authorization without proving ownership.

The low-level Envelope v1 migration engine merged in PR #313 is not safe to run against production data through the normal Host key provider until this ownership gap is closed.

## 2. Repository evidence

### 2.1 AI Module credential storage

`Modules/AI_Module/credential/sqlite.go` defines the credential table with only:

- `ref TEXT PRIMARY KEY`
- `value BLOB NOT NULL`

The credential row has no installation ID, workload ID, registration ID, provenance, owner, or ownership revision.

### 2.2 AI configuration references

`Modules/AI_Module/configuration/credential_reference.go` updates configuration-to-credential references using compare-and-swap. The configuration model currently has no Host-owned workload owner field.

`Modules/AI_Module/configuration/credential_reference_integrity_test.go` explicitly verifies that multiple configurations can reference the same credential reference. The storage model therefore represents a reference graph, not an ownership relation.

Even a complete list of configurations referencing a credential does not prove which workload owns those configurations. The database does not encode that fact.

### 2.3 Host identity and ownership

The Linux Host identity registry resolves authenticated process evidence to a Host-issued registration, installation ID, and workload ID. This authenticates a live process; it does not retrospectively establish ownership of rows already present in a shared Module database.

The Host credential ledger stores the correct durable ownership tuple, but its records must be created by trusted Host lifecycle code. The ledger cannot derive ownership from a legacy opaque reference.

ADR-018 also states that Modules cannot establish or transfer Host ownership by choosing or asserting a credential reference. Its normal lifecycle assumes Host-assigned references.

### 2.4 Migration engine boundary

PR #313 adds a resumable, plaintext-verified, compare-and-swap SQLite migration primitive. It does not provide:

- a trusted owner mapping for each legacy row;
- a Host operator authentication/approval mechanism;
- a Host ownership-adoption transaction;
- an atomic cross-component replacement of legacy references and configuration references;
- production migration orchestration or a CLI.

The migration engine must remain a low-level primitive until these prerequisites exist.

## 3. Unsafe approaches rejected

The following approaches are not acceptable:

1. **Grant every discovered reference to the current authenticated workload.** A Module process identity does not prove that every row in a shared database belongs to that workload.
2. **Trust installation/workload IDs supplied with a list of refs.** Those values are claims, not independent ownership evidence.
3. **Infer ownership from configuration references.** A configuration-to-credential relation is not a configuration-to-workload ownership relation.
4. **Infer ownership from opaque reference format or UUID generation time.** The identifier is not an authorization credential and carries no authenticated provenance.
5. **Automatically create active ledger records during migration.** This bypasses the pending/verification/activation lifecycle and makes migration itself a privilege-granting operation.
6. **Use the ordinary provisioning handle as an adoption approval.** Existing payloads were not created under that attempt; retroactively treating them as pending provisioning would misrepresent the lifecycle.

## 4. Required design gates before implementation

### Gate A — Establish authoritative legacy ownership evidence

Choose and document an ownership source that exists independently of the legacy reference itself. Candidates requiring explicit validation include:

- a Host-controlled per-workload database/storage boundary with verified filesystem ownership and a trusted mapping from that storage location to the Host workload identity; or
- an authenticated Host operator approval workflow that reviews and approves an explicit mapping from each legacy configuration/resource to a stable installation/workload principal.

A Module-reported inventory may supply facts about which rows and configurations exist, but it MUST NOT be treated as proof of workload ownership by itself.

The repository currently does not define a Host operator identity, approval authorization policy, or durable operator audit trail. These must be designed before an operator approval path can be implemented.

### Gate B — Define legacy sharing semantics

A credential may be referenced by multiple configurations. The design must determine whether those configurations:

- belong to one workload and share one credential ownership tuple; or
- belong to different workloads, in which case sharing requires explicit Host policy and separate, intentional grants or a new credential per workload.

Do not silently fan out one legacy credential grant to every workload that can reference the same row.

### Gate C — Define reference-preserving or reference-replacement migration

ADR-018's normal provisioning path uses Host-assigned references. Legacy references predate that guarantee.

The implementation must explicitly decide whether adoption preserves a legacy ref as a narrowly scoped compatibility exception or creates a new Host-assigned ref and migrates all dependent configuration references. If references are replaced, define a recoverable saga across payload creation, configuration compare-and-swap, verification, old-payload deletion, and Host ledger activation. No partial failure may leave a configuration pointing to a missing payload or grant a workload access prematurely.

### Gate D — Reuse lifecycle safety, not bypass it

Any approved adoption path must:

- create a durable, auditable Host-side adoption intent before changing authorization;
- bind the intent to one exact installation/workload/purpose/reference and immutable evidence/approval digest;
- be idempotent and resistant to replay or changed-input retries;
- keep normal Wrap/Unwrap denied until the payload is verified and the Host ledger is active;
- use explicit failure and recovery states for interrupted adoption;
- invalidate outstanding adoption authority on expiry, revocation, or Host restart as appropriate;
- never store plaintext credentials, DEKs, KEKs, or bearer approvals in the ledger or logs.

The existing provisioning handle is scoped to new payload creation and MUST NOT be repurposed without a separate design decision.

### Gate E — Operator migration controls

Before production migration is enabled, define an operator workflow with:

- authenticated and authorized operator identity;
- explicit preview of every proposed owner mapping and shared-reference relationship;
- explicit approval before durable adoption;
- offline maintenance requirements and a verified restorable backup;
- bounded batches, resumability, per-row outcome reporting without secret material;
- a verification report proving that every expected payload and configuration reference remains resolvable;
- a rollback/recovery procedure and a durable, redacted audit trail.

## 5. Recommended implementation order

1. Define the Host-owned resource/workload ownership source and operator authorization boundary. Do not implement an adoption RPC before this is accepted.
2. Add a Module inventory contract that reports credential refs and configuration-reference relationships without claiming ownership.
3. Define explicit sharing and reference replacement semantics.
4. Add a durable Host adoption-intent model and state machine, separate from new-credential provisioning.
5. Implement Host-controlled adoption orchestration with tests for wrong-owner attempts, shared references, replay, concurrent mutation, restart, partial failure, and revocation.
6. Add an operator command only after the trusted approval and audit path exists.
7. Integrate the PR #313 migration engine into that controlled workflow and add production-like E2E coverage.

## 6. Current operational restriction

Until all gates above are satisfied:

- Do not run `MigrateSQLiteCredentialsToEnvelopeV1` against production data through the normal HostKeyProvider.
- Do not create active ledger grants from legacy credential refs based only on Module inventory or caller input.
- Do not enable automatic migration or startup fallback.
- Keep Host-backed startup fail-closed when legacy rows remain.

## 7. Audit conclusion

The next implementation is **not** a bulk adoption endpoint. The next prerequisite is an authoritative ownership/provenance contract and a Host operator authorization model. Once those are defined, the adoption state machine can be implemented without weakening ADR-018 or the existing credential lifecycle guarantees.
