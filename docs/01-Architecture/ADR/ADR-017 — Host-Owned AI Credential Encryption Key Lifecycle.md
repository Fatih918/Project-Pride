# ADR-017 — Host-Owned AI Credential Encryption Key Lifecycle

**Status:** Accepted  
**Date:** 2026-12-13  
**Category:** Platform Security / Secret Management  
**Decision ID:** ADR-017  
**Related:** ADR-015 — Single Host Platform Composition Architecture; ADR-016 — Host-Owned Workload Identity and Credential Lifecycle

---

## 1. Context

The AI Module persists provider credentials in SQLite through an AES-256-GCM encrypted store. The current standalone executable obtains one 32-byte key from `PRIDE_AI_CREDENTIAL_ENCRYPTION_KEY` (base64) through `EnvironmentKeySource`.

The current implementation provides encryption at rest only while the same key remains available. It does not define secure key provisioning, storage permissions, key identifiers, rotation, recovery, backup, or migration from one key to another. Replacing or losing the environment value can make existing credentials undecryptable. Generating a replacement key must never be treated as recovery.

This application-data encryption key is distinct from TLS workload private keys and certificates covered by ADR-016. The AI Module must not become the platform-wide key authority.

## 2. Decision

PRIDE SHALL make the canonical Host (or a narrowly scoped Host-owned key-management subsystem) the authority for provisioning and lifecycle management of persistent application-data encryption keys used by Modules.

The AI Module remains a credential consumer and encryption client. Its key abstraction may accept key material or a narrowly scoped cryptographic/key-provider handle supplied by Host, but it MUST NOT create, persist, rotate, back up, or recover the platform master key independently.

The standalone environment key source remains an explicit development/bootstrap mechanism. It is not the production key-management architecture.

## 3. Key hierarchy and storage format

The target design SHALL use envelope encryption:

1. Host provisions and protects a versioned key-encryption key (KEK) for the installation/deployment security domain.
2. A fresh cryptographically random data-encryption key (DEK) is generated for each credential record.
3. The credential plaintext is encrypted with AES-256-GCM under its DEK.
4. The DEK is wrapped with AES-256-GCM under the active KEK.
5. The persisted envelope contains a format version, KEK identifier, payload nonce/ciphertext, and wrapped-DEK nonce/ciphertext. It MUST NOT contain plaintext key material.

The envelope format MUST be unambiguous and versioned. Authentication associated data MUST bind both payload encryption and DEK wrapping to the credential reference, format version, suite, and key ID so ciphertext cannot be silently transplanted between records. The normative byte-level format, parser limits, AAD construction, legacy migration rules, and deterministic test vector are specified in [AI credential envelope format v1](../../../Modules/AI_Module/docs/credential-envelope-v1.md).

A key identifier is a non-secret selector, not key material. Key identifiers MUST be stable and unique within the installation's key namespace. Unknown versions or unavailable key identifiers MUST fail closed.

## 4. Ownership and boundaries

### 4.1 Host / Host-owned key subsystem

Host owns:

- Key generation and installation identity.
- KEK custody and access policy.
- Active-key selection and key identifiers.
- Platform-specific secure storage integration or a narrowly scoped protected key service.
- Key rotation orchestration and retirement eligibility.
- Backup/recovery policy and administrative recovery procedures.
- Audit events for key lifecycle operations, without logging key material.

Host MAY use OS-backed secure storage or a protected Host-managed helper/IPC service. The selected mechanism may differ by deployment profile, but it MUST preserve least privilege, authenticated callers, and the same lifecycle semantics. This ADR does not select a particular Windows, macOS, or Linux keystore.

### 4.2 AI Module

The AI Module owns:

- Credential payload encryption/decryption using the supplied key-provider boundary.
- Versioned envelope parsing and validation.
- Credential-record encryption and persistence.
- Reporting missing keys, unsupported envelope versions, and authentication failures as explicit errors.
- A resumable, verifiable rewrap operation when invoked by an authorized lifecycle coordinator.

The AI Module MUST NOT silently create a replacement KEK when existing encrypted records are present. It MUST NOT log key material, plaintext credentials, or decrypted provider secrets.

### 4.3 SDKs and other Modules

SDKs and unrelated Modules MUST NOT receive the installation KEK merely because they share the Host process tree. Access is granted only to the workload that requires credential encryption/decryption and only through an explicit Host policy.

## 5. Provisioning and first-run behavior

- Production provisioning MUST occur through Host-owned setup or an authenticated Host key service.
- The key MUST be generated with a cryptographically secure random source and protected before encrypted credential storage is initialized.
- Key storage permissions MUST restrict access to the Host authority and authorized workload identity.
- A missing key with an existing credential database is a hard startup/readiness failure. The system MUST NOT generate a new key and continue.
- A fresh installation with no encrypted credential records may be provisioned explicitly by Host. AI Module startup itself MUST NOT silently decide that an absent key means a new installation.
- Environment-based key injection is allowed only as a documented development/test/bootstrap mode with explicit operator control. It MUST NOT be described as secure automatic production provisioning.

## 6. Rotation and retirement

Rotation SHALL be non-destructive and crash-recoverable:

1. Host provisions a new KEK with a new key identifier while retaining all old KEKs required by existing envelopes.
2. New credential records use the new active KEK.
3. Existing wrapped DEKs are rewrapped under the new KEK without decrypting and re-encrypting credential payloads.
4. Progress is durable and idempotent. A restart can safely resume or verify the operation.
5. Each record is authenticated and verified after rewrap; partial or corrupt records fail closed and are reported without deleting the old envelope.
6. The old KEK is retired only after a complete inventory proves no retained envelope, backup, or supported recovery artifact requires it.

Rotation MUST NOT mutate the payload DEK or credential plaintext. Concurrent writes and rotation MUST be serialized or coordinated so newly created records cannot be missed. The implementation must define atomicity, progress tracking, retry behavior, and key-retirement evidence.

## 7. Backup, restore, loss, and recovery

- Database backups and key backups are separate security assets and MUST be protected independently.
- A recoverable backup set MUST include the exact KEK versions needed to decrypt the database snapshot, or a documented Host recovery mechanism capable of restoring them.
- Backing up the SQLite database without the corresponding protected key material is not a valid credential-recovery backup.
- Key backups MUST NOT be stored beside the database in the same access boundary or committed to source control.
- Restore MUST verify that every referenced KEK identifier is available before declaring credential storage ready.
- If a KEK is irretrievably lost, affected credential ciphertext is unrecoverable. The system MUST report this explicitly; it MUST NOT pretend that regenerating a key restores access.
- Recovery may require re-entering provider credentials and replacing the affected credential records. This is credential re-provisioning, not decryption recovery.
- Recovery procedures MUST preserve configuration/reference integrity and must not delete records until replacement credentials have been verified.

## 8. Failure and security requirements

The implementation MUST fail closed for:

- Missing or unauthorized KEK.
- Unknown key identifier or envelope version.
- Invalid key length or malformed envelope.
- AEAD authentication failure or ciphertext tampering.
- Incomplete or unverifiable rotation.
- Restore snapshots whose required key versions are unavailable.

Errors, logs, metrics, and diagnostics MUST expose only non-secret identifiers and operational state. They MUST NOT include raw key bytes, plaintext credentials, wrapped key material, or provider response bodies. Key identifiers and cryptographic fingerprints may be exposed only where operationally necessary and must not be confused with secret material.

## 9. Alternatives considered

### 9.1 One static environment key for production

Rejected. It provides no managed provisioning, permissions, key identifiers, rotation, or recovery workflow and makes key loss an opaque startup/decryption failure.

### 9.2 Re-encrypt every credential payload under each new master key

Rejected as the target rotation mechanism. It requires plaintext credential processing during rotation and creates a larger crash-consistency surface. Envelope encryption allows KEK rotation by rewrapping per-record DEKs.

### 9.3 Each Module manages its own master key

Rejected. It fragments platform key custody and conflicts with Host ownership in ADR-015/ADR-016.

### 9.4 Mandate one OS keystore immediately

Deferred. Host must provide consistent semantics across deployment profiles; the concrete backend is selected after supported profiles and Host runtime capabilities are defined.

## 10. Implementation gates

- [x] Define the versioned envelope encoding, AAD rules, legacy migration rules, and deterministic test vector ([AI credential envelope format v1](../../../Modules/AI_Module/docs/credential-envelope-v1.md)).
- [x] Define the Host-to-workload credential key service contract and authorization model (PR under review; protocol contract only, no runtime service).
- [ ] Implement a development-only environment provider with explicit mode selection and safe diagnostics.
- [ ] Implement envelope encryption with per-record DEKs and KEK identifiers.
- [ ] Define and implement SQLite schema/storage migration from the legacy nonce+ciphertext format.
- [ ] Implement resumable, concurrency-safe DEK rewrapping and old-key retirement checks.
- [ ] Implement Host-owned provisioning and platform-specific key custody for each supported deployment profile.
- [ ] Define protected key backup, restore validation, loss handling, and operator recovery runbooks.
- [ ] Add tests for missing/unknown keys, tampering, wrong AAD, legacy migration, interrupted rotation, concurrent writes, restore, and key retirement.
- [ ] Add end-to-end tests proving database backup plus key recovery restores credential resolution without exposing key material.
- [ ] Audit logs, diagnostics, and support bundles for secret/key redaction.

## 11. Scope guardrails

This ADR does not authorize:

- A production master-key file stored beside the SQLite database.
- Silent key generation by the AI Module when a key is missing.
- Automatic fallback to a different key after decryption failure.
- Logging or returning raw key material or decrypted provider credentials.
- A platform-specific key-management implementation inside the AI Module.
- Treating TLS workload private keys from ADR-016 as interchangeable with application-data encryption keys.

The implementation MUST preserve ADR-015's single canonical Host ownership and must not create a second platform authority.


## 12. Host Credential Key Service contract

The canonical protocol is
`contracts/pride/cryptography/v1/credential_key.proto`, documented in
[Host Credential Key Service Contract v1](../../../Modules/AI_Module/docs/credential-key-service-v1.md).

The service exposes only DEK wrapping and unwrapping operations. Host selects
the active KEK and retains KEK custody; raw KEK bytes are never returned to the
AI Module. The AI Module's envelope provider interface delegates wrap/unwrap
operations rather than retrieving KEK material. A transient DEK crosses the
authenticated local IPC boundary because payload AEAD remains owned by the AI
Module.

Host MUST authenticate the actual OS peer, map it to a Host-owned workload
registration, and authorize the AI credential purpose and credential-reference
namespace. Caller-supplied workload identities are not authoritative. The
service is local IPC only and is not a public TCP API.

This protocol is a contract, not runtime evidence. Host process registration,
cross-platform IPC, key custody, authorization enforcement, audit, rotation,
backup, and recovery remain unimplemented.
