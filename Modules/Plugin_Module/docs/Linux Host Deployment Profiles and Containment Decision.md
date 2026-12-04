# Linux Host Deployment Profiles and Containment Decision

**Decision:** PLR-LINUX-ADR-0001  
**Version:** 1.0.0  
**Status:** Accepted deployment direction; runtime profile approval pending  
**Date:** 2026-12-04  
**Related:** PBC-LINUX-0001, PBC-0002, PLR-ADR-0008

## 1. Context

PRIDE must support two Linux Host launch experiences:

1. A Host managed as a systemd service.
2. A Host launched as a desktop application from an interactive user session.

The selected product direction is **both**. This is a decision about supported Host deployment modes, not a blanket declaration that both modes can safely execute hostile native Plugin payloads.

The Linux containment contract requires two nested, independently controlled boundaries: a Host-owned runtime boundary containing Bootstrap and all descendants, and a Bootstrap-owned payload boundary containing the Plugin and all descendants. Both boundaries must be assigned before untrusted code executes. Process groups, PID enumeration, and post-start migration do not satisfy this contract.

## 2. Decision

PRIDE will support both Host deployment modes, with a capability-gated runtime activation policy.

- The Host identifies its actual deployment mode from trusted launch/integration context. It must not trust a Plugin manifest, environment variable supplied by a Plugin, or caller-provided request field to select a more privileged mode.
- Deployment mode is descriptive input to profile selection. It is not proof of containment.
- A mode may expose Host UI, management APIs, installation, discovery, and other non-runtime capabilities even when runtime activation is unavailable.
- Runtime activation is permitted only when a named, reviewed Linux containment profile has completed all required feature, authority, lifecycle, and adversarial checks.
- If a required check is missing, inconclusive, unsupported, or fails, activation is denied. There is no process-group, PID-based, or best-effort fallback.

## 3. Deployment profile matrix

| Host mode | Host deployment support | Initial Plugin activation status | Required ownership model |
|---|---|---|---|
| systemd service | Supported target | Not approved until a named profile passes all gates | systemd-managed delegated cgroup subtree or a reviewed broker with equivalent guarantees |
| desktop application | Supported target | Not approved by default | An independently managed containment owner must outlive the desktop Host process and clean up its runtime boundaries |
| desktop application with verified systemd-user/broker integration | Supported candidate profile | Pending feasibility and adversarial verification | Explicitly delegated manager/broker ownership; never inferred from the presence of systemd alone |

A regular desktop process cannot be treated as its own independent crash-cleanup authority. If the Host is the only owner of its cgroup directory, abrupt Host death can leave the runtime boundary populated. The desktop mode therefore remains runtime-disabled until a manager or broker lifecycle is demonstrated to retain ownership, detect Host death, terminate the complete outer boundary, and reconcile stale generations.

Likewise, a systemd service is not automatically approved merely because it runs under systemd. The exact unit delegation, controller availability, permissions, process placement, and owner-death behavior must be probed and verified.

## 4. Containment architecture

The implementation target remains the nested cgroup v2 design in PBC-LINUX-0001:

```text
trusted manager / delegated PRIDE parent
└── runtime-<generation>                 # Host-owned outer boundary
    ├── bootstrap                        # trusted Bootstrap
    └── payload-delegation               # delegated narrowly to Bootstrap
        └── payload                      # hostile Plugin + descendants
```

Required properties:

1. The manager/broker retains independent authority over the outer runtime boundary.
2. Bootstrap controls only its delegated payload subtree.
3. The Plugin receives no writable cgroupfs view, migration handle, ancestor control descriptor, or boundary-control capability.
4. Both boundaries are established before the corresponding process executes untrusted code.
5. Bootstrap can terminate the complete payload subtree and confirm `cgroup.events: populated 0`.
6. The Host/manager can terminate the complete outer subtree without Bootstrap cooperation and confirm it is empty.
7. Resource, filesystem, network, namespace, credential, and syscall policies are separately enforced and read back before activation.

The implementation must respect cgroup v2 controller distribution and no-internal-process constraints. It must not create a partial hierarchy and attempt to repair it after launching Bootstrap.

## 5. Mode detection and profile selection

The Host must separate three concepts:

- **Deployment mode:** how this Host instance was launched (systemd service or desktop).
- **Observed platform facts:** cgroup v2 mount/hierarchy, effective controllers, kernel features, delegated path, ownership and permissions, manager/broker identity, and supported process-placement primitives.
- **Verified containment profile:** a versioned policy result proving that the exact deployment mode and observed environment satisfy the complete PBC-LINUX-0001 and PBC-0002 requirements.

Only the third concept can authorize activation.

Observed facts are not themselves authorization. In particular:

- `cgroup.kill` being present does not prove correct delegation or host-crash cleanup.
- `systemd` being present does not prove that the Host unit has a suitable delegated subtree.
- Running as root does not prove payload privilege separation.
- A successful cgroup write does not prove race-free placement before the first payload instruction.
- A desktop session having a user service manager does not prove that a manager-owned lifecycle survives Host death.

The profile result must be bound to the active Host generation and the exact manager/delegation identity. A stale or mismatched result must not authorize a new runtime.

## 6. Implementation sequence

### Phase A — non-activating discovery

Implement read-only Linux environment discovery and structured diagnostics. This phase may report facts, but it must not create cgroups, launch Bootstrap, or authorize activation. Missing or inaccessible evidence is reported as unknown, not assumed supported.

### Phase B — systemd service feasibility profile

Target a narrowly named systemd service profile first. Prove:

- private delegated cgroup v2 subtree creation and ownership;
- correct controller availability and subtree layout;
- independent cleanup after Host crash/restart;
- atomic/pre-execution Bootstrap and payload placement;
- Bootstrap-only delegation of the inner subtree;
- Host-only control of the outer subtree;
- resource and authority policy enforcement;
- all PBC-0002 and LNX-01 through LNX-12 adversarial tests.

This phase does not imply generic Linux or all-distribution support.

### Phase C — desktop feasibility profile

Evaluate desktop mode independently. A desktop profile is eligible only if a trusted manager or broker owns runtime boundaries independently of the desktop Host process and provides the same termination and recovery guarantees. If that cannot be established without unsafe privilege escalation, desktop Plugin activation remains unsupported while desktop Host management remains available.

### Phase D — activation integration

Only after a named profile passes independent review may its verifier be connected to `RuntimeActivationAuthorizer`. The existing deny-by-default adapter remains the fallback. No profile may be enabled by configuration alone.

## 7. Explicitly rejected approaches

- Treating process groups or sessions as hostile-process containment.
- Enumerating descendants and assigning them after launch.
- Fork/exec followed by writing the PID to `cgroup.procs` when Plugin instructions may run first.
- Giving the Plugin write access to its own or ancestor cgroup controls.
- Giving Bootstrap write access to the Host-owned outer boundary.
- Assuming a cgroup directory is cleaned up when its creating process exits.
- Enabling runtime activation because a kernel version, distribution name, or systemd executable is detected.
- Falling back to a weaker mechanism when a required cgroup feature is absent.

## 8. Acceptance criteria

The deployment decision is implemented only when:

- Both Host launch modes are represented explicitly and tested.
- Deployment mode cannot be spoofed by Plugin-controlled input.
- Discovery reports unknown separately from supported and unsupported.
- No discovery-only result can authorize activation.
- systemd and desktop profiles are evaluated independently.
- Every approved profile is versioned and bound to its manager/delegation identity.
- The outer and inner containment boundaries, crash cleanup, race-free placement, and policy controls are proven.
- Adversarial tests demonstrate all applicable PBC-0002 and Linux-specific invariants.
- Unsupported and partially configured systems remain fail-closed.

## 9. Consequences

This decision preserves both deployment experiences without weakening the security contract. It intentionally allows a period in which the desktop Host is usable for management but cannot launch Plugin runtimes. It also prevents systemd service packaging from being mistaken for proof of containment.

The first implementation target is non-activating discovery followed by a narrowly named systemd service feasibility profile. Desktop containment is a separate gate, not an assumed side effect of supporting both launch modes.
