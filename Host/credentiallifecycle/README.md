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

## Host-issued credential references

`BeginCredentialProvisioning` generates a fresh 128-bit random credential
reference inside Host, then creates the pending ownership record and bounded
provisioning attempt before returning the reference and handle to its trusted
caller. Reference collisions are retried a bounded number of times; storage,
validation, and entropy-source failures are returned without falling back to
caller-supplied references.

The lower-level `BeginProvisioning` method remains available for internal
coordinator tests and trusted composition code that already has a canonical
ownership key. New provisioning entry points must use
`BeginCredentialProvisioning` so the AI Module cannot choose the reference
that becomes the Host ownership identity.

## Explicit limitations

This remains a Host-internal foundation, not a complete production
provisioning workflow or Host process composition. Provisioning-scoped DEK
wrapping and its durable operation-ID/request-fingerprint claim are
implemented separately in `credentialkeys` and
`ExecuteProvisioningWrap`. The claim prevents a different request from
reusing an operation identity, but an identical retry re-executes wrapping
and can produce a fresh nonce/ciphertext; it is not byte-identical response
replay.

The remaining integration work is to expose a trusted Host provisioning
boundary, connect the AI Module's encrypted payload creation to the
Host-issued reference and provisioning handle, verify the durable payload
through the authenticated Module control plane, and activate ownership only
after verification. The Host must supply trusted Module verifier/deleter
adapters before enabling credential lifecycle operations. A validate-then-wrap
sequence outside the coordinator is not safe.


## Owner-scoped provisioning status query

The authenticated credential-key RPC exposes a read-only status query for an exact credential reference. The transport derives installation and workload identity from the authenticated local IPC principal; the caller cannot supply or override either identity. The query returns only the durable lifecycle state (pending, active, revoking, or revoked). It never returns the provisioning handle, handle hash, ledger metadata, authorization grants, or key material.

This query is intended for recovery after an activation RPC has an uncertain transport outcome. Active proves Host committed ownership; pending means activation did not commit; revoking and revoked mean the credential must not be treated as usable. Unknown references and references belonging to another workload both return NotFound to avoid disclosing cross-workload existence. The query itself does not mutate lifecycle state or replace the Module durable recovery journal.
