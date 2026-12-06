# Linux systemd Host self-placement

PlaceCurrentHostInSystemdControl is the mandatory first mutating step for a
systemd-service Host before domain controllers are enabled or any
Bootstrap/Plugin worker is constructed or started.

## Required startup order

1. systemd starts the exact delegated Host service.
2. Trusted unit-reader obtains live Id, ControlGroup, ActiveState, Delegate,
   and DelegateControllers properties.
3. The Host creates or verifies the empty host-control domain child using
   descriptor-relative mkdir/open operations with no symlink following.
4. The Host verifies its current cgroup is exactly the service root.
5. The Host moves its own PID into host-control through that child's
   cgroup.procs.
6. The Host verifies its PID is present in host-control and the service root
   has no direct processes.
7. Only then may the Host enable domain controllers and provision runtime
   boundaries. The read-only provisioning preflight runs after this sequence.

The preparation step creates only the fixed direct child named
`host-control`; it does not accept a path from Plugin or runtime input. It
does not enable controllers, alter ownership, or move any process.

## Safety behavior

- The live manager must report the exact active delegated unit and all
  required controllers (cpu, memory, pids, io).
- The service root must contain only the current Host PID before the move.
- host-control must be an empty domain cgroup before the move.
- Paths are opened component-by-component with O_NOFOLLOW and verified to
  reside on cgroup v2.
- A second call is idempotent only when the service root is empty and the
  current Host PID is already in host-control.
- A successful cgroup write is insufficient: the implementation reads back
  both cgroup process lists and /proc/self/cgroup.
- Any failure must abort Host startup. The function never authorizes runtime
  activation and has no fallback to PID/process-group migration.

A failure after the kernel move but before read-back verification is an
indeterminate startup state. The caller must keep the Plugin subsystem
unavailable and fail the Host startup; it must not attempt an unverified
rollback or continue worker startup.

## Scope

This implementation supports only systemd-service mode. Ordinary desktop
launch remains unsupported by this mechanism and requires a separate trusted
authority/broker. A concrete unit installation that pre-creates host-control
and wires this function into the Host executable's earliest startup path is
still required before claiming end-to-end systemd deployment support.
