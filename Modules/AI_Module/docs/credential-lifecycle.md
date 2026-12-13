# AI Module credential lifecycle

## Current resource model

AI configurations and credentials are separate resources. A configuration stores a credential reference; it does not own the credential record. Multiple configurations may refer to the same credential reference.

Consequences of the current model:

- Creating a configuration with an existing credential reference requires that reference to resolve successfully.
- The persistent SQLite configuration store repeats that validation in its insert statement. A configuration row with a non-empty credential reference is inserted only if the credential exists at the time of the write.
- Creating a configuration from a supplied secret creates a new credential first. If configuration validation or persistence then fails, the Module attempts to delete that newly-created credential as compensation.
- If compensation itself fails, the returned error preserves both the original configuration failure and the cleanup failure.
- Deleting a configuration through the configuration store does not delete its credential. This preserves independent-resource behavior and avoids deleting a credential that may be shared.
- The persistent SQLite credential store rejects deletion with `credential.ErrInUse` while any row in `ai_configurations` references the credential.
- The reference check and credential deletion are one conditional SQL `DELETE` statement. Configuration insertion uses the complementary conditional `INSERT ... SELECT`. Both write to the same SQLite database file, so SQLite serializes the competing writes: either configuration creation commits first and deletion is rejected, or deletion commits first and configuration creation is rejected.
- Reference usage is derived from `ai_configurations` at write time. No separately maintained reference counter is used.

These guarantees apply to the production SQLite stores sharing the same database file. `MemoryStore` remains a test/development fixture and does not implement cross-domain reference enforcement. Direct SQL mutations or alternate store implementations can bypass the SQLite adapter safeguards. The schema does not yet declare a foreign-key constraint, so operational code must continue to use the store APIs.

## Behavior verified in the current implementation

- Sharing is structurally allowed: multiple configurations may use the same `CredentialRef`.
- `credential.Service.Update(ref, secret)` overwrites the secret stored under the same reference. Every configuration using that reference therefore observes the replacement on its next resolution. This is shared-secret mutation, not isolated per-configuration rotation.
- `credential.Service.Delete(ref)` is strict: it reports `credential.ErrNotFound` when the reference is already absent and preserves `credential.ErrInUse` while any configuration references it.
- `credential.Service.DeleteIdempotent(ctx, ref)` is reserved for trusted lifecycle recovery adapters. It treats only `credential.ErrNotFound` as successful completion, so a retry after an uncertain prior delete is safe. It continues to return `credential.ErrInUse`, cancellation, and storage failures. It does not bypass configuration reference protection or expose a workload-facing deletion operation.
- `ConfigurationStore.Delete(ref)` removes the configuration and clears active selection when applicable, but deliberately leaves the credential record untouched.
- The standalone executable opens configuration and encrypted credential stores against the same SQLite DSN. They are separate store abstractions, but their conditional writes enforce reference integrity at the shared database boundary.

## Explicitly unresolved policy

The current model does not define exclusive credential ownership, garbage collection, or rotation across multiple configurations as one coordinated operation.

The configuration package now provides a scoped rotation operation. It creates a new credential reference, then uses compare-and-swap to move exactly one configuration from its expected old reference to the new reference. A stale expected reference is rejected. The old credential is deliberately retained because other configurations may still share it. The operation requires a provider-client invalidator; invalidation occurs only after the reference replacement succeeds. If invalidation fails, the new credential is retained because the configuration already references it, and the error is returned to the caller. The caller must reconcile/retry invalidation before treating rotation as fully operational.

This is not a distributed transaction across credential storage, configuration storage, and provider clients. A process crash after creating the new credential but before replacing the configuration can leave an orphan credential. A crash after replacement but before invalidation can leave old provider clients cached until process restart or explicit invalidation. Durable recovery and a transactional outbox/reconciliation mechanism remain open. In-place `credential.Service.Update(ref, secret)` remains a shared-secret replacement, not isolated single-configuration rotation.

The compensation step spans credential creation and configuration persistence and is not a distributed transaction. A process crash between those steps can still leave an orphan credential; durable recovery for that failure window remains future work.

## First-run bootstrap rollback

When first-run bootstrap creates a configuration but cannot select it, the executable removes the configuration first and then removes its newly-created credential. If configuration deletion fails, the credential is deliberately retained so the remaining configuration does not point to a deleted secret. If either cleanup operation fails, its error is joined with the original selection failure.

This is compensating cleanup, not a cross-store transaction. A process crash between bootstrap steps can still leave durable partial state and requires a future recovery mechanism.


## Configuration deletion and provider cache lifecycle

The configuration service exposes a deletion operation that requires an explicit
`ConfigurationInvalidator`. It first verifies that the configuration exists,
then invalidates the configuration-scoped provider clients across registered
implementations, and only then deletes the persistent configuration row.

This ordering is intentional:

- If invalidation fails, deletion is aborted and the configuration remains
  available. The caller receives the invalidation error.
- If invalidation succeeds but persistence deletion fails, the provider client
  may have been evicted while the configuration remains. This is safe: a later
  execution can create a fresh client.
- The configuration store continues to clear active selection transactionally
  when deleting the selected configuration.
- Deletion does not delete the credential. Credentials remain independent
  resources and may be shared by other configurations.

The operation fails closed when no invalidator is supplied. Callers must pass
the implementation resolver (or another invalidator that covers every provider
cache used by the runtime). Direct calls to `ConfigurationStore.Delete` bypass
this lifecycle coordination and should remain limited to low-level storage
operations, tests, and controlled bootstrap compensation.

This is an in-process lifecycle guarantee. A process crash and durable
reconciliation of provider-cache state are not relevant to the persisted
configuration row, because provider clients are process-local and disappear
when the process exits. Rotation's separate crash windows across credential
creation, reference replacement, and invalidation remain unresolved.


## Public error metadata redaction

The gRPC error boundary sanitizes metadata before serializing it into the
public AIError detail. Sanitization recursively copies nested maps and
collections, redacts values under sensitive field names (API keys, tokens,
credentials, passwords, authorization, private keys, and cookies), and
scrubs recognized secret formats or assignments embedded in string values.
Ordinary operational metadata such as provider names and retryability flags is
preserved. The input metadata tree is not mutated.

This is a defense-in-depth boundary, not a general-purpose secret detector.
Opaque secret values placed under innocuous field names and formats not
recognized by the sanitizer cannot be reliably identified. Producers must
never put credentials or raw provider response bodies into error metadata.

### Producer audit (2026-12-12)

The production AI Module source audit covered all 58 non-test Go files under
`Modules/AI_Module` on the merged PR #280 baseline.

Findings:

- No production call site of `(*errors.Error).WithMetadata` was found. The
  method remains available as an API, but current production code does not
  attach custom metadata to standardized AI errors.
- No production code directly populates `AIError.Metadata`; the gRPC boundary
  is the only production serializer for that field.
- Gemini, Ollama, and OpenAI currently populate `provider.Response.Metadata`
  with provider/model identifiers. This is successful execution metadata,
  forwarded by adapters into `ExecuteResponse.Metadata`; it is distinct from
  `AIError.Metadata`.
- Provider failures may retain an internal cause through `WithCause`, but the
  public error string and gRPC `AIError` detail expose only the standardized
  code/message/request ID and explicitly attached, sanitized metadata. The
  cause is not copied into the public error detail.

This is a point-in-time source audit, not a permanent guarantee that future
metadata producers will be safe. Any future use of `WithMetadata` or direct
error metadata construction must include a producer-level test and must not
include credentials, raw provider response bodies, or opaque secret values.
The gRPC sanitizer remains mandatory defense in depth.

The audit does not cover application logs, crash diagnostics, or support
bundles; their redaction policy and tests remain open.

## Application-data encryption key lifecycle

The current standalone composition still uses `EnvironmentKeySource` and
`PRIDE_AI_CREDENTIAL_ENCRYPTION_KEY` (base64-encoded 32-byte AES-256 key).
This is a transitional development/bootstrap mechanism, not a production
provisioning or recovery system. The application-data key is distinct from
TLS workload private keys and certificates governed by ADR-016.

ADR-017 establishes the target ownership and lifecycle policy:

- The canonical Host (or a narrowly scoped Host-owned key subsystem) owns key
  generation, custody, authorization, active-key selection, rotation,
  backup/restore, and recovery.
- The AI Module remains a credential consumer. It must not silently generate
  a replacement key when the key is absent or decryption fails.
- The target storage format uses envelope encryption: a random per-credential
  DEK encrypts the secret, and a versioned Host-managed KEK wraps the DEK.
  The persisted envelope carries a format version and non-secret KEK ID.
- KEK rotation rewraps DEKs; it does not re-encrypt credential plaintext.
  Rotation must be durable, idempotent, concurrency-safe, and resumable.
- Database backups and protected key backups are separate assets. A database
  snapshot without the KEK versions required by its envelopes is not a
  recoverable credential backup.
- Irretrievable KEK loss means affected ciphertext cannot be decrypted.
  Re-entering provider credentials is re-provisioning, not cryptographic
  recovery.

ADR-017 is a policy decision, not implementation evidence. The current
AES-GCM format remains the legacy nonce+ciphertext representation and has no
key ID or envelope version. No production Host key service, OS keystore
integration, envelope migration, rotation workflow, or key backup/restore
implementation is claimed complete. These gates remain open until implemented
and covered by migration, crash-recovery, and end-to-end tests.

## Versioned credential envelope specification

The normative v1 binary envelope, AES-256-GCM suite identifiers, exact AAD
construction, parser validation rules, legacy-record detection/migration
requirements, and deterministic test vector are defined in
[credential-envelope-v1.md](credential-envelope-v1.md).

The v1 codec is merged and implements a strict parser/marshaller,
AES-256-GCM payload encryption, per-record DEKs, and credential-reference AAD.
The Host key boundary is defined by
[credential-key-service-v1.md](credential-key-service-v1.md) and the canonical
`CredentialKeyService` protocol. The AI Module receives only wrapped DEKs
from Host operations; raw KEK material is not exposed through the provider
interface. Deterministic vector, round-trip, tampering, parser-boundary, and
missing-key tests cover the codec.

The production executable is deliberately unchanged: it still persists the
legacy nonce+ciphertext blob and uses the environment-backed single-key source.
The envelope codec is not selected by production composition. The Host
protocol is a contract only; no running Host key service, authenticated IPC
implementation, SQLite migration, mixed-format reader, migration command,
KEK rotation, or backup/restore workflow is implemented. Do not deploy v1
envelopes until the Host key service and migration gates are complete.


## Host-to-Module payload deletion control RPC

The AI Module now has a dedicated CredentialLifecycleService control-plane
listener. It is enabled only when PRIDE_AI_LIFECYCLE_ADDR is configured and
binds only to an explicit loopback IP. It is separate from the workload-facing
AIService listener and cannot be started without non-nil mTLS transport
credentials.

Required settings:
- PRIDE_AI_LIFECYCLE_TLS_CERT_FILE
- PRIDE_AI_LIFECYCLE_TLS_KEY_FILE
- PRIDE_AI_LIFECYCLE_TLS_CLIENT_CA_FILE
- PRIDE_AI_LIFECYCLE_ALLOWED_HOST_SPIFFE_ID

The server requires a client certificate chaining to the configured CA and
containing the exact configured Host SPIFFE URI SAN. No wildcard, prefix, or
trust-domain-only matching is accepted. There is no plaintext or insecure-local
mode for this listener. If enabled, transport settings are validated before
database opening or initial configuration bootstrap.

DeleteCredentialPayload delegates to credential.Service.DeleteIdempotent.
The Module remains the sole owner of encrypted payload storage; the Host is
not given a database path or direct storage access. Repeated deletion is safe
when the payload is already absent. If any AI configuration still references
the credential, the RPC returns gRPC FailedPrecondition and does not bypass
the SQLite reference check.

This endpoint is a control-plane API, not part of pride.ai.v1.AIService, and
must never be registered on the workload-facing listener. The Host outbound
mTLS client, certificate provisioning/rotation, and Host PayloadDeleter
adapter are not implemented by this change. This listener alone does not
complete end-to-end Host credential revocation.
