# Host Credential Lifecycle Coordinator

The coordinator is the single serialized control-plane path between the
Host-owned credential ownership ledger, runtime authorization, and Module
payload lifecycle operations.

## Ownership and concurrency boundary

The Host must construct exactly one coordinator for a ledger/authorizer pair.
All ownership state transitions and authorization snapshot publications must
go through that instance. The ledger and Authorizer must not be mutated
independently after composition. The coordinator mutex serializes operations
within that Host instance; this package does not provide distributed locking
or multi-Host active/active semantics.

The ledger remains the durable source of truth. Runtime grants are a complete
projection of records in the active state only. Pending, revoking, and revoked
records never appear in the authorization snapshot.

## Provisioning attempts

- **BeginProvisioning:** atomically creates a pending ownership record and one
  active provisioning attempt. The coordinator generates a 256-bit random
  bearer handle and returns it once to the trusted Host caller. Only its
  SHA-256 hash is persisted. The handle is bound to the exact ownership tuple
  by the ledger primary key and expires within the configured maximum
  provisioning TTL (currently ten minutes).
- **Handle validation:** the coordinator decodes the handle, hashes it, checks
  the exact pending record, and verifies active state and expiry. A handle is
  not a normal credential grant and does not authorize Unwrap, payload reads,
  or ordinary credential use. The validation helper is internal; callers
  must not split validation from a later privileged operation because doing
  so would create a time-of-check/time-of-use race.
- **Activation:** requires the original provisioning handle, verifies the
  exact durable Module payload through the trusted PayloadVerifier, invalidates
  the attempt, transitions pending to active, and publishes the active
  authorization snapshot.
- **Expiry:** periodic Reconcile invalidates expired attempts and aborts their
  pending ownership records through revoking, idempotent payload cleanup, and
  revoked. A still-valid pending attempt is not aborted by periodic
  reconciliation.
- **Startup recovery:** RecoverStartup invalidates every pending attempt from
  the previous Host runtime, then cleans up pending/revoking payloads before
  credential operations are made available.

The raw bearer handle is never written to SQLite. The ledger stores only a
fixed-size SHA-256 digest, lifecycle state, creation time, expiry, and update
time. Attempt creation and pending ownership insertion share one SQLite
transaction. Attempt invalidation is idempotent.

## Lifecycle operations

- **Revoke:** invalidate any outstanding attempt, persist active or pending to
  revoking first, publish the complete snapshot (which excludes the record),
  delete the Module payload, and finally persist revoking to revoked. A failed
  delete leaves a durable revoking tombstone, with authorization withdrawn,
  so cleanup can be retried safely.
- **Reconcile:** rebuild the complete runtime snapshot from active records,
  abort pending records with expired, invalidated, or missing provisioning
  attempts, and retry cleanup for records already in revoking. It deliberately
  leaves pending records with a live unexpired attempt untouched.
- **RecoverStartup:** call exactly once during Host startup, before credential
  operations are accepted. It rebuilds the active authorization snapshot and
  aborts all pending records left by the previous Host runtime. Do not call
  this method from periodic workers.

PayloadDeleter.DeleteCredential must be idempotent. A crash can occur after
payload deletion but before the final ledger transition; recovery will retry
the deletion before marking the record revoked.

## Explicit limitations

This is still a Host-internal foundation, not a production provisioning RPC.
It does not yet implement the dedicated provisioning-only DEK wrap operation,
a durable request-fingerprint/idempotency journal for wrap replay, Host-side
credential-reference generation, or production Host process composition.
The next integration step must execute attempt validation and the initial DEK
wrap as one coordinator-serialized operation; a validate-then-wrap sequence
outside the coordinator is not safe. The Host must supply trusted Module
verifier/deleter adapters before enabling credential lifecycle operations.
