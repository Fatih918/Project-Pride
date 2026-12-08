# Linux systemd Host startup composition

The Plugin module now exposes a dedicated Linux startup entry point:
`startup.InitializeSystemdHostWithRuntimeAttachmentRecovery`.

It enforces this order:

1. Caller acquires and retains `startup.RecoveryLock`.
2. The function creates or verifies the direct `host-control` child through
   the delegated cgroup directory, without following symlinks.
3. It moves the current Host PID into `host-control` using live systemd
   manager evidence.
4. It verifies the service root is empty, the Host remains in `host-control`,
   and the required controllers are available from the kernel.
5. It enables missing `cpu`, `memory`, `pids`, and `io` controllers in the
   service root's `cgroup.subtree_control`, then reads the kernel state back.
6. Only after verified controller state does it run installation recovery.
7. It then runs lifecycle recovery.
8. It reconciles runtime attachments.
9. It reconciles persisted runtime state.
10. It finally constructs and returns Plugin discovery.

Any placement or controller-enablement failure, incomplete evidence, or
activation-authorizing result aborts startup before Plugin recovery or
discovery. The returned placement result also carries the verified controller
set; neither placement nor controller enablement authorizes worker activation.

## Caller obligations

- Hold the cross-process RecoveryLock for the complete subsystem lifetime.
- Use the exact systemd service unit name from trusted Host configuration.
- The active delegated unit must permit the Host to create one child
  cgroup and delegate `cpu`, `memory`, `pids`, and `io`. The Host creates or
  verifies the empty `host-control` domain child, moves itself into it, then
  enables the required controllers on the now-empty service root.
- Call this entry point instead of the generic
  `InitializeWithRuntimeAttachmentRecovery` for systemd-service mode.
- Do not use this entry point for desktop mode. Desktop requires its own
  trusted placement authority and lifecycle contract.
- Do not start Bootstrap/Plugin workers before this function returns successfully.

## Integration boundary

This composes Host placement with the Plugin module's existing startup
recovery API. The repository currently has no standalone Host executable in
this module, so the application-level caller must select this entry point.
Concrete systemd unit installation/provisioning and a privileged integration
fixture remain separate requirements. Runtime activation remains
deny-by-default.


## Payload broker identity integration

When Linux per-runtime Bootstrap/Payload accounts and the independent payload
broker are installed, the application must use
`startup.InitializeSystemdHostWithPayloadBrokerInstallation` rather than the
lower-level runtime-only entry point.

The integrated sequence is:

1. Acquire and retain the Host `startup.RecoveryLock` for the complete
   subsystem lifetime.
2. Complete systemd Host placement and delegated-controller verification.
3. Recover interrupted Plugin installation operations.
4. Recover Plugin lifecycle journal operations.
5. Reconcile runtime attachments.
6. Reconcile persisted runtime observations.
7. Invoke the Linux identity installation coordinator's
   `ReconcileForStartup`. It reads only verified persisted runtime identities,
   provisions Bootstrap/Payload accounts, atomically publishes the assignment
   snapshot, then updates only the broker's configured Bootstrap socket GID.
8. Start the `PayloadBrokerHostSession`. It publishes a fresh session ID and
   an empty authorization snapshot before returning successfully.
9. Construct and expose Plugin discovery.

The identity coordinator uses a dedicated installation-operation lock. Its
lock path must be distinct from the process-lifetime Host startup lock; do not
pass the Host lock path to `RecoveryFileInstallationLock`. Both locks must
reside in root-owned private local storage and must never be unlinked while
processes may hold them.

If identity provisioning, assignment publication, broker configuration
replacement, or fresh Host-session publication fails, startup returns an
error and discovery remains unavailable. The Host application must then exit
the startup attempt; it must not continue serving Plugin lifecycle requests.

The application composition must retain the exact same
`PayloadBrokerHostSession` instance for cgroup provisioning, launch-boundary
resolution, cleanup publication, and operation-scoped release. Every
`CgroupProvisionRequest` must receive the active session ID through
`ApplyToProvisionRequest`; do not accept a session ID from Plugin metadata.

This remains a composition API, not a standalone Host executable. The
repository does not yet contain the final application-level constructor that
opens every repository on the shared database and wires these adapters.
