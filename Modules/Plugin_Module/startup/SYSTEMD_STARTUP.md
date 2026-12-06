# Linux systemd Host startup composition

The Plugin module now exposes a dedicated Linux startup entry point:
`startup.InitializeSystemdHostWithRuntimeAttachmentRecovery`.

It enforces this order:

1. Caller acquires and retains `startup.RecoveryLock`.
2. The function creates or verifies the direct `host-control` child through
   the delegated cgroup directory, without following symlinks.
3. It moves the current Host PID into `host-control` using live systemd
   manager evidence.
4. Only after verified placement does it run installation recovery.
5. It then runs lifecycle recovery.
6. It reconciles runtime attachments.
7. It reconciles persisted runtime state.
8. It finally constructs and returns Plugin discovery.

Any placement failure, incomplete placement result, or activation-authorizing
placement result aborts startup before Plugin recovery or discovery. The
placement result is evidence of Host location only; it does not authorize
worker activation.

## Caller obligations

- Hold the cross-process RecoveryLock for the complete subsystem lifetime.
- Use the exact systemd service unit name from trusted Host configuration.
- The active delegated unit must permit the Host to create one direct child
  cgroup. The Host creates or verifies the empty `host-control` domain child
  before moving itself; it does not enable controllers at this stage.
- Call this entry point instead of the generic
  `InitializeWithRuntimeAttachmentRecovery` for systemd-service mode.
- Do not use this entry point for desktop mode. Desktop requires its own
  trusted placement authority and lifecycle contract.
- Do not start Bootstrap/Plugin workers or enable delegated domain controllers
  before this function returns successfully.

## Integration boundary

This composes Host placement with the Plugin module's existing startup
recovery API. The repository currently has no standalone Host executable in
this module, so the application-level caller must select this entry point.
Concrete systemd unit installation/provisioning and a privileged integration
fixture remain separate requirements. Runtime activation remains
deny-by-default.
