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
