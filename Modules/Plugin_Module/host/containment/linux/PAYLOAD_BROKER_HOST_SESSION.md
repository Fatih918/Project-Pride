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

## Runtime lifecycle composition

`PayloadBrokerHostRuntime` is the Linux systemd-service composition adapter
that connects the session coordinator to the runtime process lifecycle:

1. Construct it with the broker state publisher, ordinary worker preparation
   delegate, trusted Bootstrap cgroup resolver, cgroup binding provisioner,
   systemd Host unit, and resource-limit policy.
2. Call `Start` before exposing Runtime Start, Bootstrap, or Plugin discovery.
   The adapter is not usable before the fresh empty session snapshot succeeds.
3. Pass the same `PayloadBrokerHostRuntime` to the runtime process adapter as
   its worker preparation, launch-boundary provider, operation-scoped releaser,
   and launch committer. It injects one session ID into provisioning requests.
4. Worker preparation returns a launch request only after the READY binding
   has been projected into the broker identity snapshot. If publication fails,
   the exact start operation is rolled back and no launch request is returned.
5. Configure the same object through
   `RuntimeCleanupCoordinator.SetBindingStatePublisher` alongside the Linux
   containment binding revoker. Disconnect cleanup then refreshes the broker
   snapshot after durable revocation and before marking the attachment RELEASED.

If broker-state refresh fails during normal cleanup, the attachment remains
RELEASING and supervisor ownership is retained for retry. The broker's
independent durable-binding validation remains the authorization backstop.

## Integration boundary

This coordinator is a reusable primitive, not a claim that the repository has
a concrete Host executable. The current `Project-Pride` repository exposes
startup and runtime composition packages but no standalone Host application
entry point. The older `Pride_prototype` repository contains a Windows
service/desktop prototype that starts a Python Brain; it is not the current
Go Plugin Host and must not be wired into this Linux cgroup flow.

The application-level Host must:
- create the publisher and provisioner from trusted installation configuration;
- construct `PayloadBrokerHostRuntime` and pass it to
  `startup.InitializeSystemdHostWithPayloadBrokerRuntime`; that startup entry
  point starts the broker session after placement and all recovery/reconciliation
  but before constructing or returning Plugin discovery;
- use that same runtime adapter for process preparation and launch-boundary resolution;
- configure it as the cleanup coordinator's binding-state publisher alongside the platform revoker; and
- keep activation deny-by-default until the Bootstrap and payload launch boundary is implemented and validated.

This PR does not implement the application-level Host executable, installer
account provisioning, owner-death cleanup, Bootstrap cgroup management, or
payload launch-before-execution. It does not authorize Plugin activation.


## Startup integration

Use `startup.InitializeSystemdHostWithPayloadBrokerRuntime` for Linux
systemd-service deployments. Its enforced order is:

1. Host cgroup placement and controller verification.
2. Installation recovery.
3. Lifecycle recovery.
4. Runtime attachment reconciliation.
5. Persisted runtime observation/reconciliation.
6. `PayloadBrokerHostRuntime.Start`, which publishes the fresh empty session
   and identity snapshot.
7. Plugin discovery construction and return.

If broker session publication fails, startup returns no discovery service.
The generic systemd startup entry point remains available for configurations
that do not enable the payload broker, but it does not provide this session
authorization guarantee.
