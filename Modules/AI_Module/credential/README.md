# Credential package

Credential storage and Envelope v1 encryption remain owned by the AI Module.
In Host-backed production composition, credential references are issued by
Host through `CredentialProvisioningService`; the Module stores only the
encrypted payload under that exact reference.

Use `NewEnvelopeEncryptedStore` with a HostKeyProvider for Envelope v1.
Provisioning additionally requires a backing store implementing
`CreateOnlyStore`, which atomically refuses to replace an existing reference.
Do not use the legacy `Service.Create` helper in Host-backed production
composition; it remains only for compatibility with local/test/legacy stores.

See [Host-owned AI credential provisioning](../docs/credential-provisioning.md)
for lifecycle, failure, and recovery semantics.


Host-backed production composition must use
`NewCredentialProvisioningServiceWithJournal` with a durable
`ProvisioningJournal`. The standalone executable opens the SQLite journal in
the same database file as credential payloads and calls `Recover` before it
serves requests. Journal records contain only a credential reference, phase,
and timestamps. They never contain secrets, DEKs, KEKs, wrapped keys, or
one-time provisioning handles. Recovery consults the authenticated Host status
query and fails startup closed if lifecycle state cannot be reconciled.
