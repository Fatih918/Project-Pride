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

The current model does not define exclusive credential ownership, garbage collection, credential rotation across configurations, or provider-cache invalidation.

Credential rotation should create a new credential reference and explicitly move the intended configuration(s) to it. The old reference should remain available while any configuration still uses it. In-place `Update` of a shared reference must be treated as an explicit shared-secret replacement, not as ordinary single-configuration rotation. The public API and authorization policy for that operation remain to be designed.

The compensation step spans credential creation and configuration persistence and is not a distributed transaction. A process crash between those steps can still leave an orphan credential; durable recovery for that failure window remains future work.

## First-run bootstrap rollback

When first-run bootstrap creates a configuration but cannot select it, the executable removes the configuration first and then removes its newly-created credential. If configuration deletion fails, the credential is deliberately retained so the remaining configuration does not point to a deleted secret. If either cleanup operation fails, its error is joined with the original selection failure.

This is compensating cleanup, not a cross-store transaction. A process crash between bootstrap steps can still leave durable partial state and requires a future recovery mechanism.
