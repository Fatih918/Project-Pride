# Host-to-Module credential payload verification

The Host `PayloadVerifier` adapter calls
`CredentialLifecycleService.VerifyCredentialPayload` over the existing
authenticated mTLS connection established by `LifecycleClient`.

Before dispatch, the adapter validates the full Host ownership key and sends
only the opaque credential reference. Installation ID, workload ID, and
purpose remain Host-owned context; the Module does not accept those fields as
caller assertions.

The Module checks that the exact record exists in its persistent encrypted
store and that the stored Envelope v1 is structurally parseable. It does not
unwrap or decrypt the payload. This is intentional: the Host cannot activate
normal DEK authorization until verification succeeds.

The Host coordinator still owns the state transition. It invokes the verifier
while the record is pending, invalidates the one-time provisioning attempt,
transitions ownership to active, and publishes the authorization snapshot.
Any verification failure leaves the record pending and unauthorized.

Verification is not a cryptographic proof that the encrypted payload contains
a valid provider secret. It proves durable presence and envelope structure
only. Provider-secret validation is a separate provider/configuration concern.
