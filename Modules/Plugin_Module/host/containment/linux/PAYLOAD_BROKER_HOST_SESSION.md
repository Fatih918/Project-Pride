# Linux payload broker Host session coordination

The Linux containment package exposes `PayloadBrokerHostSession` as the
Host-owned coordinator for the broker's per-process authorization session.

## Required Host composition order

1. Construct `PayloadBrokerHostStatePublisher` with the read-only binding
   lister and trusted root-owned session, identity, and assignment paths.
2. Construct `PayloadBrokerHostSession` and call `Start` before exposing
   Runtime Start, Bootstrap operations, or Plugin discovery.
3. `Start` generates a fresh unpredictable session ID and publishes it.
   Because no persisted binding can legitimately carry this fresh ID yet,
   the initial identity snapshot must be empty. This invalidates broker
   identities from a prior Host process.
4. Obtain the ID using `HostSessionID`. Every trusted
   `CgroupProvisionRequest` must pass through
   `ApplyToProvisionRequest`; a conflicting caller-supplied session ID is
   rejected.
5. After a successful binding transition, call
   `PublishAfterBindingChange` before considering the broker identity map
   refreshed. In particular, refresh after READY publication and after
   revocation/removal transitions.
6. Treat any publication failure as a failed Host operation and keep
   activation unavailable until a successful refresh.

The broker independently validates the current durable binding, generation,
Host session, active systemd unit, and peer credentials on every request.
Therefore an old identity entry left on disk after a failed refresh does not
restore authority for a revoked binding. A newly READY binding is not
delegated until the corresponding identity snapshot is published.

## Integration boundary

This coordinator is a reusable primitive, not a claim that the repository has
a concrete Host executable. The current `Project-Pride` repository exposes
startup and runtime composition packages but no standalone Host application
entry point. The older `Pride_prototype` repository contains a Windows
service/desktop prototype that starts a Python Brain; it is not the current
Go Plugin Host and must not be wired into this Linux cgroup flow.

The application-level Host still must:
- create the publisher from its trusted installation configuration;
- call `Start` before Plugin subsystem exposure;
- retain the returned session object for the Host process lifetime;
- inject the session into every runtime provisioning request;
- refresh publication after each successful READY/revoked/removed binding
  transition; and
- keep activation deny-by-default until the Bootstrap and payload launch
  boundary is implemented and validated.

This PR does not implement the application-level Host executable, installer
account provisioning, owner-death cleanup, Bootstrap cgroup management, or
payload launch-before-execution. It does not authorize Plugin activation.
