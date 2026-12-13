# Host Credential Lifecycle Coordinator

The coordinator is the single serialized control-plane path between the
Host-owned credential ownership ledger, runtime authorization, and Module
payload cleanup.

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

- Activate: CAS pending to active, then publish a complete snapshot. If
  publication fails, access remains fail-closed and startup/retry reconciliation
  can republish the durable active record.
- Revoke: persist active or pending to revoking first, then publish the
  complete snapshot (which now excludes the record), then delete the Module
  payload, and finally persist revoking to revoked. This ordering ensures a
  crash before snapshot publication cannot cause startup reconciliation to
  restore the revoked grant. Once revoking is durable, policy publication is
  completed independently of caller cancellation. A failed delete leaves the
  durable record in revoking, with authorization withdrawn, so cleanup can be
  retried safely.
- Reconcile: rebuild the complete runtime snapshot from durable active
  records, then finish interrupted pending and revoking cleanup. A pending
  record is considered an abandoned in-flight operation after Host startup and
  is driven through revoking to revoked.

PayloadDeleter.DeleteCredential must be idempotent. A crash can occur after
payload deletion but before the final ledger transition; recovery will retry
the deletion before marking the record revoked.

## Explicit limitations

This package does not implement the production Module payload deletion
adapter, Host process composition, cross-process coordinator locking, or
AI Module credential migration. It must not be wired into workload-facing
RPCs. The Host composition layer must enforce the single-coordinator
invariant and supply a trusted, idempotent payload deleter before enabling
credential lifecycle operations.
