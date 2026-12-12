# AI Module credential lifecycle

## Current resource model

AI configurations and credentials are separate resources. A configuration stores a credential reference; it does not own the credential record. Multiple configurations may refer to the same credential reference.

Consequences of the current model:

- Creating a configuration with an existing credential reference requires that reference to resolve successfully.
- Creating a configuration from a supplied secret creates a new credential first. If configuration validation or persistence then fails, the Module attempts to delete that newly-created credential as compensation.
- If compensation itself fails, the returned error preserves both the original configuration failure and the cleanup failure.
- Deleting a configuration through the configuration store does not delete its credential. This preserves the existing independent-resource behavior and avoids deleting a credential that may be shared.
- The persistent SQLite credential store rejects deletion with `credential.ErrInUse` while any row in `ai_configurations` references the credential. The reference check and delete are one conditional SQL `DELETE` statement.
- The persistent SQLite configuration store conditionally inserts a configuration with a credential reference only when that credential exists. This closes the check-then-delete race: SQLite serializes the competing write statements, so either the configuration insert wins and deletion is rejected, or deletion wins and configuration creation is rejected.
- These guarantees apply to the production SQLite stores sharing the same database file. `MemoryStore` remains a test/development fixture and does not implement cross-domain reference enforcement. Direct SQL mutations or alternate store implementations can bypass the SQLite adapter safeguards.

## Explicitly unresolved policy

The current model does not define exclusive credential ownership, garbage collection, credential rotation across configurations, or provider-cache invalidation. Explicit sharing remains allowed. Persistent SQLite reference integrity is now enforced by deriving references from configuration rows at write time; no separately maintained reference counter is used.

### Behavior verified in the current implementation

- Sharing is structurally allowed: configuration creation accepts an existing `CredentialRef` after resolving it, and the data model has no exclusive-owner field.
- `credential.Service.Update(ref, secret)` overwrites the secret stored under the same reference. Every configuration using that reference therefore observes the replacement on its next resolution; this is shared-secret mutation, not isolated per-configuration rotation.
- `credential.Service.Delete(ref)` deletes the record without checking whether configurations still reference it. Existing configurations can consequently become unusable.
- `ConfigurationStore.Delete(ref)` removes the configuration and clears active selection when applicable, but deliberately leaves the credential record untouched.
- The standalone executable opens configuration and encrypted credential stores against the same SQLite DSN, but they are separate store abstractions and their current operations do not provide a cross-domain reference-integrity transaction.

### Credential reference integrity

The persistent SQLite implementation now allows explicit sharing while rejecting deletion of a referenced credential. It derives references from `ai_configurations` rather than maintaining a mutable reference counter. Configuration insertion and credential deletion use complementary conditional SQL write statements against the same database file; SQLite serializes these writes, avoiding a check-then-delete race across the separate store connections.

This guarantee is scoped to the production SQLite adapters. The in-memory test/development stores do not provide cross-domain enforcement, and direct SQL or alternate store implementations can bypass it. The schema does not yet declare a foreign-key constraint, so operational code must continue to use the store APIs.

Credential rotation should create a new credential reference and explicitly move the intended configuration(s) to it. The old reference should remain available while any configuration still uses it. In-place `Update` of a shared reference must be treated as an explicit shared-secret replacement, not as ordinary single-configuration rotation. The public API and authorization policy for that operation remain to be designed.

The compensation step spans two independent stores and is not a distributed transaction. A process crash between credential creation and configuration persistence can still leave an orphan credential; durable recovery for that failure window remains future work.

## First-run bootstrap rollback

When first-run bootstrap creates a configuration but cannot select it, the executable removes the configuration first and then removes its newly-created credential. If configuration deletion fails, the credential is deliberately retained so the remaining configuration does not point to a deleted secret. If either cleanup operation fails, its error is joined with the original selection failure.

This is compensating cleanup, not a cross-store transaction. A process crash between bootstrap steps can still leave durable partial state and requires a future recovery mechanism.
