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
- `credential.Service.Delete(ref)` is rejected by the persistent SQLite store while at least one configuration references the credential. The service preserves `credential.ErrInUse` for callers using `errors.Is`.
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
