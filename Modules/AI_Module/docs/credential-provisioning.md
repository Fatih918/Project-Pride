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

A failure after Begin leaves a pending Host record. The bounded provisioning
attempt expires, and Host reconciliation/startup recovery aborts it and
idempotently deletes any payload that was stored. The Module does not grant
itself ownership or fall back to normal DEK wrapping.

Activation may have committed at Host even if the RPC response is lost. Since
Host activation is idempotent for an already-active record, the Module makes
one immediate retry using the same reference and handle while the caller
context remains usable. If both attempts fail, the method returns the
Host-issued reference together with an error; the caller MUST treat the
reference as unusable until activation is confirmed or revoked.

Configuration management treats a returned reference plus an error as a
partially completed Host-owned operation and requests Host revocation. If
configuration persistence fails after provisioning succeeds, it also requests
Host revocation rather than deleting the payload directly. Host revocation
withdraws authorization before deleting the Module payload. If Host has
durably entered the revoking state but payload deletion fails, that cleanup
remains recoverable by Host lifecycle reconciliation. If the revoke RPC itself
has an uncertain transport outcome, the Module surfaces that uncertainty
alongside the original operation error; a durable Module-side retry journal is
not part of this milestone and remains a crash-recovery acceptance gap. The Module does not persist the one-time
handle or DEK. An interrupted pending attempt is handled by Host recovery.

The provisioning wrap protocol binds a stable operation ID and request
fingerprint, but does not replay byte-identical wrapped responses. This flow
does not retry a wrap automatically. If a future transport retry is added,
the caller must reuse the same DEK, handle, and operation ID for the exact
same request. A restart loses the transient DEK and therefore requires Host
pending-attempt recovery rather than reconstruction of the interrupted
operation.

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
