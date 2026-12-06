# Linux systemd Host startup composition

The Plugin module now exposes a dedicated Linux startup entry point:
`startup.InitializeSystemdHostWithRuntimeAttachmentRecovery`.

It enforces this order:

1. Caller acquires and retains `startup.RecoveryLock`.
2. The function verifies/moves the current Host PID into the pre-created
   systemd `host-control` cgroup using the live systemd manager reader.
3. Only after verified placement does it run installation recovery.
4. It then runs lifecycle recovery.
5. It reconciles runtime attachments.
6. It reconciles persisted runtime state.
7. It finally constructs and returns Plugin discovery.

Any placement failure, incomplete placement result, or activation-authorizing
placement result aborts startup before Plugin recovery or discovery. The
placement result is evidence of Host location only; it does not authorize
worker activation.

## Caller obligations

- Hold the cross-process RecoveryLock for the complete subsystem lifetime.
- Use the exact systemd service unit name from trusted Host configuration.
- Ensure trusted systemd setup has pre-created the empty `host-control`
  domain child before starting the Host.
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
