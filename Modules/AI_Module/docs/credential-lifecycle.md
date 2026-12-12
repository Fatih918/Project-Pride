# AI Module credential lifecycle

## Current resource model

AI configurations and credentials are separate resources. A configuration stores a credential reference; it does not own the credential record. Multiple configurations may refer to the same credential reference.

Consequences of the current model:

- Creating a configuration with an existing credential reference requires that reference to resolve successfully.
- Creating a configuration from a supplied secret creates a new credential first. If configuration validation or persistence then fails, the Module attempts to delete that newly-created credential as compensation.
- If compensation itself fails, the returned error preserves both the original configuration failure and the cleanup failure.
- Deleting a configuration through the configuration store does not delete its credential. This preserves the existing independent-resource behavior and avoids deleting a credential that may be shared.
- Deleting a credential directly does not rewrite configurations that refer to it. Such configurations will fail credential resolution until repaired.

## Explicitly unresolved policy

The current model does not define credential ownership, reference counting, garbage collection, credential rotation across configurations, or provider-cache invalidation. These require a separate lifecycle policy and must not be inferred from the current reference field.

### Behavior verified in the current implementation

- Sharing is structurally allowed: configuration creation accepts an existing `CredentialRef` after resolving it, and the data model has no exclusive-owner field.
- `credential.Service.Update(ref, secret)` overwrites the secret stored under the same reference. Every configuration using that reference therefore observes the replacement on its next resolution; this is shared-secret mutation, not isolated per-configuration rotation.
- `credential.Service.Delete(ref)` deletes the record without checking whether configurations still reference it. Existing configurations can consequently become unusable.
- `ConfigurationStore.Delete(ref)` removes the configuration and clears active selection when applicable, but deliberately leaves the credential record untouched.
- The standalone executable opens configuration and encrypted credential stores against the same SQLite DSN, but they are separate store abstractions and their current operations do not provide a cross-domain reference-integrity transaction.

### Proposed reference-integrity policy (not yet implemented)

The safest default is to keep credentials independently addressable and allow explicit sharing, while preventing deletion of a credential that is still referenced by one or more configurations. Reference counts should be derived from configuration records rather than maintained as a second mutable counter.

Enforcement must be atomic with configuration create/update/delete and credential deletion. A check-then-delete implemented as two unrelated store calls is not sufficient because a configuration could acquire the reference between the check and deletion. The implementation should use a single transactional persistence boundary (or an equivalent database-enforced constraint) and include concurrency tests.

Credential rotation should create a new credential reference and explicitly move the intended configuration(s) to it. The old reference should remain available while any configuration still uses it. In-place `Update` of a shared reference must be treated as an explicit shared-secret replacement, not as ordinary single-configuration rotation. The public API and authorization policy for that operation remain to be designed.

The compensation step spans two independent stores and is not a distributed transaction. A process crash between credential creation and configuration persistence can still leave an orphan credential; durable recovery for that failure window remains future work.

## First-run bootstrap rollback

When first-run bootstrap creates a configuration but cannot select it, the executable removes the configuration first and then removes its newly-created credential. If configuration deletion fails, the credential is deliberately retained so the remaining configuration does not point to a deleted secret. If either cleanup operation fails, its error is joined with the original selection failure.

This is compensating cleanup, not a cross-store transaction. A process crash between bootstrap steps can still leave durable partial state and requires a future recovery mechanism.
