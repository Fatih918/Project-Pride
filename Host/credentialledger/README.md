# Host Credential Ownership Ledger

The credential ownership ledger is Host-owned authorization metadata. It is
separate from AI Module credential payload storage and contains no plaintext
credentials, DEKs, KEKs, or wrapped key material.

## SQLite backend

`OpenSQLite` opens an existing Host-private directory and creates or opens
the ledger database with restrictive file permissions. The deployment
provisioner must create the parent directory with the intended Host account as
owner and mode `0700` (or an equivalent platform-specific private
directory). Existing database files must be regular files with mode `0600`.
The current portable opener validates type and permission bits; it does not
independently verify OS account ownership. Platform deployment setup remains
responsible for that check.

The database uses SQLite WAL mode, `synchronous=FULL`, a bounded busy
timeout, schema version 1, and a single connection per store instance. The
ledger retains revoked rows as tombstones; a credential ownership key cannot
be reused after revocation.

## Record and transition rules

Each record is keyed by installation ID, workload ID, purpose, and opaque
credential reference. Only `AI_CREDENTIAL_STORAGE` is accepted today.
The initial lifecycle is:

- `pending -> active`: Host confirmed durable Module payload creation.
- `pending -> revoking`: creation was abandoned or cleanup is required.
- `active -> revoking`: Host withdraws authorization before payload deletion.
- `revoking -> revoked`: deletion/cleanup was confirmed.

Every transition requires the expected state and revision and increments the
revision atomically. Invalid transitions fail. Stale writers receive
`ErrConflict`. This package does not yet project active records into the
runtime Authorizer or perform Module reconciliation; those are subsequent
integration steps. Until that integration is complete, the existing
in-memory Authorizer remains the only runtime policy and the durable ledger
must not be treated as production authorization by itself.

## Validation

Tests cover persistence across reopen, valid and invalid transitions, stale
revision rejection, duplicate keys, tombstone retention, and unsafe path
rejection.


## Idempotent provisioning Begin

The Host ledger binds a SHA-256 digest of the caller request ID to the
authenticated installation/workload/purpose tuple and the generated credential
reference. The raw request ID and one-time handle are not stored. Replaying the
same request ID with an identical purpose/TTL returns the same reference and,
while the pending attempt remains live, rotates the stored handle hash while
preserving the original expiry. A completed or expired attempt returns its
reference and state without issuing another usable handle. Reusing the request
ID with different parameters is rejected.
