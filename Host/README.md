# Canonical Host Credential Lifecycle Boundary

**Status:** Initial implementation boundary  
**Scope:** Host-owned AI credential encryption key lifecycle only  
**Related:** ADR-015, ADR-016, ADR-017, Host Credential Key Service Contract v1

## Purpose

The repository-level `Host/` directory is the reserved root for the canonical PRIDE Host Go module. The first implementation lane is the AI credential encryption key lifecycle, not the complete Host application, Core, or Plugin runtime.

## Ownership

The Host credential lifecycle subsystem owns KEK generation and custody, active KEK selection, historical key retention, DEK wrapping/unwrapping, authenticated-workload authorization, and key lifecycle operations.

The AI Module continues to own credential payload encryption/decryption, envelope parsing, credential persistence, and payload DEK handling. Raw KEKs never cross the Host boundary. A transient DEK may cross authenticated local IPC only as defined by CredentialKeyService v1.

## Initial package boundaries

| Package | Responsibility |
|---|---|
| `Host/credentialkeys` | CredentialKeyService application logic and authorization orchestration |
| `Host/keystore` | KEK lifecycle interfaces and protected key storage adapters |
| `Host/identity` | Resolve authenticated OS process evidence to Host-owned workload registration |
| `Host/ipc` | Local authenticated transport and peer-evidence handoff |

The existing `Modules/Plugin_Module/host` tree is Plugin-specific infrastructure and is not the canonical platform Host.

## Linux file keystore (initial backend)

The first backend stores 32-byte KEKs as individual files beneath a pre-provisioned absolute directory. The directory must be owned by the configured UID and have no group/other permissions. Each key and active-key pointer must be a regular file owned by that UID with mode `0600`. Files are opened relative to a directory file descriptor with `O_NOFOLLOW`; writes use temporary files, fsync, and atomic rename. A directory flock serializes readers and writers across processes.

For a root systemd Host deployment, provision the directory as root-owned mode `0700` and construct the store with expected UID `0`. The backend rejects insecure ownership, permissions, file types, sizes, and symlinks.

**Threat model limitation:** this backend protects KEK files from unprivileged local users under the stated ownership and permission model. It does not encrypt keys at rest against disk theft, offline image access, root compromise, or a compromised Host process. It is not TPM-backed or hardware-isolated. Production deployment must explicitly accept this threat model or replace the backend with a stronger platform key custody adapter before claiming those protections.

Rotation creates a fresh KEK and atomically changes the active pointer. Previous keys are retained for decryption; this package does not retire keys.

## Security invariants

1. Production transport is local authenticated IPC; public TCP and unauthenticated loopback are prohibited.
2. Every operation authenticates the actual OS peer and resolves it to a Host-created active workload registration.
3. Caller-provided identity or ownership claims are not authorization evidence.
4. Purpose and credential-reference authorization are checked on every operation.
5. KEKs remain inside Host-controlled key custody and are never logged or serialized to callers.
6. DEKs are transient, bounded to 32 bytes, and cleared from mutable buffers as soon as practical.
7. Unknown keys, unsupported formats, authentication failures, and unavailable dependencies fail closed.
8. Key retirement requires evidence that no active envelope or supported backup references the key.

## Out of scope

This boundary does not implement the complete Host executable, Core, Plugin lifecycle, workload certificate issuance, Windows/macOS backends, production credential migration, or a general platform startup lifecycle.

The production AI Module composition remains on its current legacy key source until Host IPC, authorization, migration, and acceptance gates are complete.
