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

The compensation step spans two independent stores and is not a distributed transaction. A process crash between credential creation and configuration persistence can still leave an orphan credential; durable recovery for that failure window remains future work.

## First-run bootstrap rollback

When first-run bootstrap creates a configuration but cannot select it, the executable removes the configuration first and then removes its newly-created credential. If configuration deletion fails, the credential is deliberately retained so the remaining configuration does not point to a deleted secret. If either cleanup operation fails, its error is joined with the original selection failure.

This is compensating cleanup, not a cross-store transaction. A process crash between bootstrap steps can still leave durable partial state and requires a future recovery mechanism.
