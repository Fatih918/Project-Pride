# Canonical Host Credential Lifecycle Boundary

**Status:** Initial implementation boundary  
**Scope:** Host-owned AI credential encryption key lifecycle only  
**Related:** ADR-015, ADR-016, ADR-017, Host Credential Key Service Contract v1

## 1. Purpose

The repository-level `Host/` directory is reserved for the canonical PRIDE Host Go module and its Host-owned infrastructure.

The first implementation lane under this boundary is the AI credential encryption key lifecycle. It is not the implementation of the complete PRIDE Host application, Core, or Plugin runtime.

The Host remains the platform composition and lifecycle authority described by ADR-015. This boundary only allows a narrowly scoped Host-owned subsystem to be implemented before the full application composition root exists.

## 2. Ownership

The Host credential lifecycle subsystem owns:

- KEK generation and custody.
- Active KEK selection and stable opaque key identifiers.
- Retention and lookup of historical KEK versions.
- Wrapping and unwrapping credential DEKs through CredentialKeyService v1.
- Authorization of authenticated workload registrations for credential-key operations.
- Key lifecycle audit events that exclude all secret material.
- Rotation, rewrap coordination, backup/recovery policy, and retirement evidence.

The AI Module continues to own:

- Credential payload encryption and decryption.
- Credential envelope parsing and validation.
- Credential persistence and the payload DEK lifecycle.
- Reporting envelope and credential errors through its existing typed error contract.

The Host MUST NOT receive or persist credential plaintext or plaintext payload DEKs. A transient DEK may cross the authenticated local IPC boundary only as required by CredentialKeyService v1. Raw KEK material MUST never cross that boundary.

## 3. Initial package boundaries

The following package responsibilities are reserved. They are logical boundaries, not a claim that implementations already exist.

| Package | Responsibility | Must not own |
|---|---|---|
| `Host/credentialkeys` | CredentialKeyService application logic, request validation, authorization orchestration, wrapping/unwrapping | OS peer inspection, durable KEK storage, Host executable |
| `Host/keystore` | KEK lifecycle interfaces and protected key storage adapters | Credential payload encryption, caller authorization policy |
| `Host/identity` | Resolve authenticated OS process evidence to Host-owned workload registration and purpose/resource authorization | Certificate issuance or a general Core authorization engine |
| `Host/ipc` | Local authenticated transport boundary and peer-evidence handoff | Key custody or credential business logic |

Platform-specific implementations MUST remain explicit and independently testable. The first runtime deployment target is Linux systemd only. Other platforms remain unsupported until their peer-authentication and protected-storage adapters have implementation and acceptance evidence.

## 4. Dependency direction

- `credentialkeys` depends on narrow interfaces supplied by `identity` and `keystore`.
- `ipc` authenticates the local peer and passes trusted peer evidence to the service boundary. It does not accept caller-supplied workload identity as authoritative.
- The key service resolves the authenticated peer to a Host-owned registration and authorizes the credential reference, installation namespace, and purpose before accessing a KEK.
- The key service chooses the active KEK for wrapping. Callers cannot choose the active key.
- Unwrap accepts only a retained key ID and must authenticate the wrapped DEK using the canonical v1 AAD.
- No package in this subsystem becomes a second Host, Core, or Plugin Module.

## 5. Security invariants

1. Production transport is local authenticated IPC; public TCP and unauthenticated loopback are prohibited.
2. Every operation authenticates the actual OS peer and resolves it to a Host-created active workload registration.
3. Caller-provided PID, UID, workload ID, SPIFFE ID, trust domain, installation ID, or credential ownership claims are not authorization evidence.
4. Purpose and credential-reference authorization are checked on every operation.
5. KEKs remain inside Host-controlled key custody. They are never returned, logged, traced, or serialized to callers.
6. DEKs are transient, bounded to 32 bytes, and cleared from mutable buffers as soon as practical.
7. Unknown key IDs, unsupported envelope versions/suites, authentication failures, and unavailable dependencies fail closed. No fallback key is generated or selected.
8. Key retirement requires durable evidence that no active envelope or supported backup/restore artifact references the key.
9. Tests and documentation MUST distinguish implemented behavior from verified deployment security.

## 6. Explicitly out of scope

This boundary does not authorize implementation of:

- The complete Host executable, composition root, or platform startup lifecycle.
- Core Module or cross-domain workflow orchestration.
- Plugin lifecycle, discovery, activation, or containment.
- Workload certificate issuance, CA selection, SPIFFE/SPIRE deployment, or trust-root management.
- Windows, macOS, or Linux desktop peer-authentication implementations.
- Production credential migration or switching AI Module production composition to envelope v1.
- A claim of production-grade secure storage before a concrete protected backend is selected and verified.

## 7. Implementation gates

The credential lifecycle lane is not production-ready until all applicable gates have evidence:

1. A protected KEK backend with explicit permissions, persistence, and restart behavior.
2. Linux systemd local IPC peer authentication with process-generation and registration binding.
3. Purpose, installation, workload, and credential-reference authorization tests.
4. CredentialKeyService v1 cryptographic interoperability tests against the AI Module envelope implementation.
5. Concurrency, tampering, key rotation, restart, backup/restore, and retirement tests.
6. Host-to-AI-Module integration tests over the authenticated transport.
7. Operational documentation for provisioning, loss, recovery, and key retirement.

Passing unit tests alone does not establish production readiness. The production AI Module composition remains on its current legacy key source until migration and Host runtime acceptance gates are complete.
