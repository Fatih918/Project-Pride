# Host-owned AI credential provisioning

The production Host-backed credential creation path is
`credential.CredentialProvisioningService`. It must be composed with the
HostKeyProvider and an Envelope v1 `EncryptedStore`. It follows this order:

1. Call Host `BeginCredentialProvisioning`; accept only the Host-issued
   credential reference, one-time handle, and future expiry.
2. Generate one transient 32-byte DEK and a stable operation ID for this
   attempt.
3. Call the Host-only provisioning wrap operation and encrypt the provider
   secret into Envelope v1.
4. Persist the ciphertext using the backing store's atomic create-only
   operation. A reference collision is an error; existing data is never
   overwritten.
5. Call Host `ActivateCredentialProvisioning`. Host verifies the exact
   persisted Module payload over the private mTLS lifecycle connection before
   publishing the active ownership grant.
6. Clear the transient DEK before returning.

## Failure and recovery semantics

The Host-backed production composition requires a SQLite provisioning journal
stored in the same database file as the Module credential payloads. The journal
contains only the Host-issued credential reference, a bounded phase, and
timestamps. It MUST NOT contain the one-time provisioning handle, provider
secret, DEK, KEK, wrapped DEK, or provider request body.

Before calling Host Begin, the Module writes a durable `begin_intent`
journal row containing a random request ID. The request ID is not a bearer
secret. Host scopes its SHA-256 digest to the authenticated installation,
workload, and purpose, and atomically binds it to one generated credential
reference. Replaying the same request ID with the same parameters returns that
same reference and rotates the one-time handle hash without extending the
original expiry. Reusing the request ID with different parameters is rejected.
Host never persists the raw request ID or provisioning handle.

If the Begin response is lost after Host commits, startup recovery replays the
same request ID. It obtains the same reference, binds it to the journal, checks
the Host lifecycle state, and revokes the incomplete attempt before clearing
the journal. If the attempt is already expired, active, revoking, or revoked,
Host returns the same reference and lifecycle state without issuing a usable
handle; recovery then performs state-appropriate reconciliation. The request
ID remains durable until the journal record is completed.

The Module records the Host-issued reference immediately after Begin and
before writing the payload. It advances the journal after the encrypted payload
has been durably inserted. The journal is removed only after Host activation
is confirmed or Host revocation is confirmed. A failed journal write prevents
activation and triggers best-effort Host revocation.

Activation may have committed at Host even if the RPC response is lost. The
Module queries the owner-scoped Host lifecycle status by credential reference;
it does not persist or replay the one-time handle. If Host reports active, the
Module verifies that a structurally valid Envelope v1 payload is still
durable, then completes the journal. If Host reports pending, the Module asks
Host to revoke and verifies the final revoked state. Revoking is retried through
the idempotent Host revocation path. Revoked records are safe to remove from
the journal. Unknown states, Host query failures, or an active record with a
missing/invalid payload fail closed and keep the recovery marker unless Host
revocation completes.

Startup recovery runs before first-run configuration bootstrap and before the
AI Module begins serving requests. Recovery errors abort startup rather than
allowing the runtime to proceed with unresolved credential ownership. This
provides restart reconciliation for the window after the Module has persisted
the Host reference. It does not make the Module the lifecycle authority: Host
remains authoritative for ownership, authorization, and revocation.

There is one remaining boundary: BeginCredentialProvisioning does not yet
accept a caller idempotency key or expose a workload-scoped pending-attempt
listing. A process crash after Host creates a pending record but before the
Module receives/persists its reference cannot be correlated by this journal.
The bounded Host provisioning TTL and Host startup recovery remain the
fallback for that narrow pre-journal window. Closing it requires a Host
protocol change and is not claimed by this PR.

Configuration management treats a returned reference plus an error as a
partially completed Host-owned operation and requests Host revocation. If
configuration persistence fails after provisioning succeeds, it also requests
Host revocation rather than deleting the payload directly. Host revocation
withdraws authorization before deleting the Module payload. If Host has
durably entered the revoking state but payload deletion fails, cleanup remains
recoverable by Host lifecycle reconciliation. The Module does not persist the
one-time handle or DEK. An interrupted pending attempt is handled by the
durable journal and Host reconciliation when its reference has been recorded.

The provisioning wrap protocol binds a stable operation ID and request
fingerprint, but does not replay byte-identical wrapped responses. This flow
does not retry a wrap automatically. A restart loses the transient DEK and
therefore requires Host pending-attempt recovery rather than reconstruction of
the interrupted operation.

## API boundary

The older `credential.Service.Create` helper remains for compatibility with
legacy/test compositions and locally managed stores. It generates a Module
reference and MUST NOT be used by a Host-backed production composition. New
Host-backed configuration services use
`NewConfigurationServiceWithProvisioner`, passing the Host-backed
`CredentialProvisioningService` and the credential resolver used to validate
existing references. The legacy constructor remains for test/development
compositions. The standalone AI Module executable now wires this service into first-run
Gemini/OpenAI credential bootstrap (M2.6.3). The same HostKeyProvider instance
backs both Envelope v1 storage and provisioning, so the Module does not open a
second Host authority connection. Ollama first-run bootstrap has no credential
secret and therefore does not create a Host credential. This does not add a
public management RPC/UI or create/modify the Host composition root.
