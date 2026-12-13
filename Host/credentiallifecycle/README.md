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

## Lifecycle operations

- **Activate:** a pending record is activated only after the injected,
  authenticated Module PayloadVerifier confirms that the exact Host-assigned
  credential reference has a durably persisted payload. Module confirmation
  is evidence of payload existence, not ownership authority. The Host performs
  the state transition and publishes the active authorization snapshot.
- **Revoke:** persist active or pending to revoking first, then publish the
  complete snapshot (which now excludes the record), then delete the Module
  payload, and finally persist revoking to revoked. A failed delete leaves the
  durable record in revoking, with authorization withdrawn, so cleanup can be
  retried safely.
- **Reconcile:** rebuild the complete runtime snapshot from active records and
  retry cleanup for records already in revoking. It deliberately leaves
  pending records untouched, so periodic reconciliation cannot abort a live
  provisioning attempt.
- **RecoverStartup:** call exactly once during Host startup, before credential
  operations are accepted. It rebuilds the active authorization snapshot and
  aborts all pending records left by the previous Host runtime by transitioning
  them through revoking, deleting any orphan Module payload, and finalizing
  revoked. Do not call this method from periodic workers.

PayloadDeleter.DeleteCredential must be idempotent. A crash can occur after
payload deletion but before the final ledger transition; recovery will retry
the deletion before marking the record revoked.

## Explicit limitations

This package does not yet persist provisioning-attempt handles, implement the
provisioning-only DEK wrap capability, or provide production Host process
composition. It also does not provide cross-process coordinator locking or
AI Module credential migration. It must not be wired into workload-facing
grant/revoke RPCs. The Host composition layer must enforce the single-
coordinator invariant and supply trusted Module verifier/deleter adapters
before enabling credential lifecycle operations.
