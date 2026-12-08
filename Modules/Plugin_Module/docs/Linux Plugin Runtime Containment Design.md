# Linux Plugin Runtime Containment Design

**Contract:** PBC-LINUX-0001  
**Version:** 0.1.0  
**Status:** Proposed design — implementation and platform approval pending; payload delegation feasibility review recorded, blocking gates unresolved  
**Related:** PLR-ADR-0008, PBC-0001, PBC-0002

## 1. Decision summary

Evaluate a **cgroup v2 nested-boundary design** as the only current Linux candidate for hostile native Plugin process-tree containment.

The design uses:
- a host-owned outer runtime cgroup containing the trusted Bootstrap and every payload process;
- a Bootstrap-managed delegated payload subtree nested beneath that outer runtime cgroup;
- kernel-backed subtree termination using `cgroup.kill`;
- host-side termination of the outer runtime cgroup, independent of Bootstrap health;
- separate, explicit resource and authority controls.

This document is a design proposal, not evidence that the design is implementable on every Linux distribution or under an ordinary unprivileged desktop session. Linux Plugin activation remains **unsupported** until every feasibility gate and PBC-0002 adversarial test passes for a named profile.

No process-group, PID enumeration, or best-effort fallback is permitted.

## 2. Threat model and security objective

Treat the Plugin payload as hostile native code. It may fork/exec, create sessions and process groups, race termination, ignore signals, exhaust resources, and attempt to access or modify cgroup control files.

The kernel and trusted host/Bootstrap binaries are trusted. Kernel compromise and host compromise are out of scope.

Required containment properties:
1. Every Bootstrap and payload descendant remains in the host-owned outer runtime cgroup.
2. Every payload descendant is also in the Bootstrap-owned inner payload subtree.
3. Bootstrap can kill the inner subtree without killing itself.
4. Host can kill the outer subtree even if Bootstrap is hung or has crashed.
5. Payload cannot migrate itself or descendants outside either boundary, alter either boundary, or obtain control-file handles.
6. Boundary assignment is complete before the first untrusted payload instruction.
7. A successful termination is reported only after kernel evidence confirms the relevant cgroup is empty.

## 3. Proposed cgroup hierarchy

The intended shape is:

```text
PRIDE delegated parent (owned/controlled by host service manager)
└── runtime-<generation>              # host-owned outer boundary
    ├── bootstrap                     # trusted Bootstrap process
    └── payload-delegation            # delegated only to Bootstrap
        └── payload                   # untrusted Plugin and all descendants
```

The exact placement of controller-enabled nodes must comply with cgroup v2's no-internal-process constraints. In particular, if controllers are enabled for child cgroups, the parent must not retain processes in a configuration that violates the domain-controller rules. The implementation must create the required leaf/subtree layout before launching Bootstrap and must not improvise the hierarchy at runtime.

The host retains ownership of the outer runtime cgroup and its control files. Bootstrap receives only the minimum authority to create/manage descendants inside `payload-delegation`. It receives no write access to the outer runtime cgroup, sibling cgroups, or the parent hierarchy.

The payload receives no writable cgroup filesystem view, cgroup directory descriptor, `cgroup.procs` handle, `cgroup.threads` handle, `cgroup.subtree_control` handle, or `cgroup.kill` handle.

## 4. Creation and assignment sequence

### 4.1 Host setup

Before Bootstrap executes, the host must:

1. Verify that the system is using a unified cgroup v2 hierarchy.
2. Verify that the required controllers and kernel features are available for the selected profile.
3. Verify that the host service manager has delegated a private subtree to PRIDE with the required ownership and controller permissions.
4. Create a generation-specific outer runtime cgroup and the complete child layout.
5. Configure and verify the outer resource envelope and the payload subtree's available controller limits.
6. Place Bootstrap in its dedicated child cgroup before it executes.
7. Make the payload delegation subtree writable only by the trusted Bootstrap security identity.
8. Retain host-only control of the outer cgroup and an independently usable cleanup path.
9. Launch Bootstrap with a minimal environment and no descriptors that expose ancestor or outer-boundary control.

If any step cannot be completed and verified, Bootstrap is not launched.

### 4.2 Bootstrap payload launch

Before starting the Plugin executable, Bootstrap must:

1. Validate PBC-0001 configuration, RuntimeIdentity, generation, immutable payload path, executable identity, and digest.
2. Create a fresh payload leaf beneath its delegated subtree.
3. Apply the exact profile's payload resource limits and verify effective values.
4. Prepare the payload's restricted credentials and filesystem/network view.
5. Create the payload process suspended or through an equivalent pre-execution mechanism.
6. Move/attach the process to the payload leaf before any Plugin instruction executes.
7. Verify membership and effective limits, then release execution.
8. Refuse activation if any operation is unsupported, ambiguous, or fails.

The exact Linux process-creation mechanism for race-free cgroup placement is a blocking implementation decision. The implementation must use a kernel-supported pre-execution placement mechanism (for example, a verified `clone3(CLONE_INTO_CGROUP)` path where supported) or a separately proven suspended/pre-exec helper design. A normal fork/exec followed by writing the PID to `cgroup.procs` is not acceptable because untrusted code could run before assignment.

The minimum kernel baseline cannot be selected by this proposal alone. Feature probes must verify the exact APIs and behavior, rather than infer support from `uname` or distribution names.

## 5. Independent termination

### 5.1 Bootstrap terminates payload

Bootstrap writes to `cgroup.kill` for the payload subtree, then waits for `cgroup.events` to report `populated 0` within the profile's bounded deadline.

Bootstrap must not report payload termination based only on:
- the root payload process exiting;
- successful signal delivery;
- an empty PID snapshot;
- a successful request to terminate.

If the subtree does not become empty within the deadline, the result is Unknown and the runtime must not return to Dormant.

### 5.2 Host terminates runtime

The host writes to `cgroup.kill` on the outer runtime cgroup and independently waits for `cgroup.events` to report `populated 0`.

This path must not depend on a Bootstrap IPC response, cleanup callback, or Bootstrap process health. The host must retain sufficient authority to perform it after Bootstrap crash or host-controlled shutdown.

### 5.3 Host crash and manager lifecycle

The design must define who owns cleanup if the PRIDE host process crashes, is killed, or is restarted. A cgroup directory does not by itself guarantee cleanup when an ordinary process exits.

A supported profile therefore requires a trusted service-manager or privileged broker lifecycle that:
- retains ownership of each runtime boundary;
- detects owner/host death;
- kills the complete outer runtime subtree;
- removes the cgroup only after it is confirmed empty;
- reconciles stale generation directories during startup.

If the only owner is the same unprivileged host process and no independent owner-death cleanup exists, the profile is unsupported.

## 6. Delegation and privilege model — blocking feasibility gate

cgroup v2 delegation is security-sensitive. A same-UID Bootstrap and Plugin must not be assumed isolated merely because they use different cgroup directories.

The implementation must prove all of the following:
- the payload cannot write to the delegated cgroup control files;
- the payload cannot write to any ancestor's `cgroup.procs` or other migration controls;
- the payload cannot obtain writable cgroupfs access through inherited mount namespaces, bind mounts, open descriptors, or filesystem paths;
- the payload cannot change cgroup ownership/permissions or enable controllers;
- Bootstrap can manage only its assigned payload subtree;
- host can still kill the outer boundary without Bootstrap cooperation.

A viable profile may require a distinct restricted payload UID, a privileged host broker, service-manager delegation, mount-namespace restrictions, or a combination. The exact mechanism must be selected and tested. If the intended deployment model cannot obtain the required privilege separation without unsafe privilege escalation, Linux runtime activation remains unsupported for that model.

Do not use a broad writable cgroupfs mount or expose the delegated parent to the Plugin.

## 7. Resource and authority controls

cgroup containment alone is not a complete sandbox. A profile must separately define and enforce:
- CPU quota/weight;
- memory maximum and swap policy;
- process/thread count limits;
- I/O limits where applicable;
- wall-clock and operation deadlines;
- filesystem visibility and writable paths;
- network access policy;
- syscall policy (for example, seccomp) and namespace policy;
- minimal UID/GID, capabilities, supplementary groups, and environment;
- no access to host IPC, bootstrap configuration, credentials, or boundary-control descriptors.

Every configured control must be read back and validated before payload execution. Unsupported controllers or policy features cause a fail-closed result. Values are host-profile-owned; Plugin metadata cannot weaken them.

## 8. Kernel and service-manager compatibility

Do not declare a generic “Linux supported” status. A support entry must identify:
- kernel release/build and architecture;
- unified cgroup v2 availability;
- `cgroup.kill` availability and verified behavior;
- required controllers and their effective availability;
- pre-execution cgroup placement mechanism availability;
- service-manager version and delegation configuration;
- required privileges and identity model;
- namespace, seccomp, and filesystem policy support.

The initial implementation target should be a narrowly named profile with a known service-manager delegation contract. Ordinary distributions, containers, WSL, rootless sessions, and custom kernels remain unsupported unless independently verified.

## 9. Required Linux adversarial tests

In addition to CT-01 through CT-12 in PBC-0002, Linux implementation tests must prove:

| Test | Attack / condition | Required result |
|---|---|---|
| LNX-01 | Payload calls `setsid` / `setpgid` | It remains in both cgroup boundaries. |
| LNX-02 | Payload forks repeatedly while inner `cgroup.kill` runs | No payload descendant remains; empty state is kernel-confirmed. |
| LNX-03 | Payload attempts writes to its own/ancestor `cgroup.procs` | Migration is denied. |
| LNX-04 | Payload attempts to access cgroupfs through inherited FDs or mount paths | No writable boundary-control access exists. |
| LNX-05 | Bootstrap is killed with active payload | Host outer-boundary cleanup kills the complete tree. |
| LNX-06 | Host is killed or crashes | Independent owner/service-manager cleanup kills the complete runtime tree. |
| LNX-07 | Host attempts outer kill while Bootstrap is hung | Outer boundary becomes empty without Bootstrap cooperation. |
| LNX-08 | Inner cgroup creation, controller setup, or pre-exec placement fails | Plugin code never executes. |
| LNX-09 | Controller limits are missing or cannot be applied | Profile probe fails before activation. |
| LNX-10 | Host restarts with stale cgroup directories | Generation-safe reconciliation kills/removes only the owned stale runtime boundary. |
| LNX-11 | Payload attempts to access Bootstrap/host control sockets and configuration | Access is denied by OS identity and namespace policy. |
| LNX-12 | Kernel lacks a required feature or cgroup v2 is not delegated | Runtime is reported unsupported; no fallback occurs. |

Tests must use purpose-built native adversarial fixtures and record kernel, architecture, service manager, identity, delegation, controller, and namespace configuration.

## 10. Implementation gates and unresolved questions

The following must be answered before coding the production containment adapter:

1. Which service-manager integration owns the outer runtime cgroup for the actual PRIDE deployment model?
2. How is the delegated subtree created and cleaned after abrupt host death?
3. Which supported kernel baseline provides the required pre-execution cgroup placement and `cgroup.kill` behavior?
4. What identity separation prevents a hostile payload from modifying Bootstrap-owned cgroup controls?
5. How are controller distribution and no-internal-process constraints satisfied for the chosen hierarchy?
6. Which exact seccomp, namespace, filesystem, and network policies are mandatory for the first profile?
7. How are feature probes versioned and represented in the host execution profile?

No answer may be replaced by a permissive fallback.

## 11. Status and release gate

This proposal does not approve Linux Plugin activation. The next work must be a feasibility spike and threat-model review against a named deployment profile. Only after the blocking questions are resolved should implementation begin.

Linux activation remains disabled until:
- this design is accepted and refined to an implementable profile;
- outer and inner cgroup boundaries are implemented;
- race-free process placement is proven;
- privilege/delegation and host-crash cleanup are proven;
- resource and authority controls are enforced;
- all applicable PBC-0002 and Linux-specific adversarial tests pass;
- independent security review approves the exact profile.


## 12. Payload delegation feasibility review

The follow-up review is recorded in [Linux Payload Delegation Feasibility Review](Linux%20Payload%20Delegation%20Feasibility%20Review.md). It confirms that the current runtime directory topology is not proof of a Bootstrap/payload authority boundary. Ownership and common-ancestor migration permissions, distinct identities, namespace restrictions, and independent owner-death cleanup remain unproven. No payload delegation implementation or activation is approved by that review.


## 13. Host publication of broker authorization state

The Linux Host now has a concrete publication primitive in
`host/containment/linux/payload_broker_host_state_linux.go`.

- A Host process creates one unpredictable session identifier with
  `NewPayloadBrokerHostSessionID`. The exact identifier must be supplied to
  every runtime cgroup provisioning request created during that Host session.
- Installer-provisioned numeric UID/GID assignments are input from a separate
  root-owned, mode-0600 assignment file. The example is
  `deploy/systemd/payload-broker-identity-assignments.example.json`. These
  values are not inferred from Plugin metadata and this component does not
  allocate operating-system users or groups.
- The publisher lists the latest durable cgroup binding for each runtime and
  emits only exact artifact-matching, READY, non-removed
  `systemd-service` bindings whose `HostSessionID` matches the current
  Host session. A READY binding without an exact identity assignment aborts
  publication.
- The generated identity snapshot and session file are written through
  descriptor-relative, no-follow directory traversal and atomic same-directory
  replacement. Files are mode 0600; file and parent directory are fsynced.
  The identity snapshot is replaced before the session file, so the new
  session identifier is not exposed before its corresponding snapshot exists.
- An empty identity snapshot is valid and denies every runtime identity. A
  revoked, removed, desktop, stale-session, or otherwise non-READY binding is
  never published.

This is a publication primitive, not yet a complete installer or Runtime Start
integration. The Host composition must create the session ID before runtime
provisioning, pass it to all provisioning requests, and invoke publication
after recovery/reconciliation and after every durable binding/identity change.
The installer must provision the assignment file and its UID/GID values from
trusted OS account setup. Until those call sites and installer ordering are
wired and tested end-to-end, the payload broker remains deny-by-default and
Plugin activation remains disabled.
