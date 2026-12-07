# Linux Payload Delegation Feasibility Review

**Review:** PBC-LINUX-0001-FR-01  
**Version:** 0.1.0  
**Status:** Candidate B selected; broker protocol/authentication implementation in progress — activation remains blocked  
**Scope:** Linux `systemd-service` deployment profile only  
**Related:** PBC-LINUX-0001, PBC-0002, PLR-ADR-0008

## 1. Executive finding

The current systemd cgroup implementation establishes a useful Host-owned runtime layout and resource envelope, but it does **not** yet establish a safe Bootstrap-to-payload delegation boundary.

In particular, the existence of `payload-delegation/payload` directories is not proof of an authority boundary. The current implementation does not configure or verify cgroup ownership and permissions for distinct Host, Bootstrap, and payload identities; it does not establish a restricted cgroup/mount namespace for the payload; and it does not prove that the payload cannot write a common ancestor's `cgroup.procs`.

The implementation must therefore continue to treat payload delegation as **unsupported**. This review does not authorize payload launch or change the deny-by-default activation gate.

## 2. Evidence from the current implementation

The current `SystemdCgroupProvisioningManager`:

- creates a generation-scoped runtime directory;
- creates `bootstrap` and `payload-delegation` as siblings;
- creates `payload` below `payload-delegation`;
- applies CPU, memory, PID, and I/O limits to the runtime root;
- verifies the expected directories are domain cgroups and empty;
- verifies `cgroup.kill` is writable for the runtime root and Bootstrap boundary;
- returns the Bootstrap relative path for the durable binding.

The current backend does **not**:

- set or read back owner UID, group, or mode for the delegation directory and cgroup control files;
- define separate Host, Bootstrap, and payload OS identities;
- prove that payload credentials cannot write `payload-delegation/cgroup.procs` or another common ancestor's `cgroup.procs`;
- create or verify a payload mount namespace or cgroup namespace;
- prove that the payload cannot inherit a writable cgroup descriptor or discover a writable cgroupfs mount;
- implement Bootstrap-owned payload creation and inner-boundary termination;
- bind each runtime to an independent systemd lifecycle owner that kills it after Host failure.

These are missing guarantees, not merely missing diagnostics.

## 3. Platform facts relevant to the decision

### 3.1 systemd delegation is a subtree ownership transfer

systemd documents `Delegate=` as a boundary below which the delegated service or scope manages its own cgroup subtree. For a service configured with `User=`, systemd makes the delegated subtree accessible to that configured user. The manager does not independently create a second security identity for a nested Bootstrap or payload child.

Therefore, setting `Delegate=yes` on the existing Host service is not, by itself, enough to create a Host/Bootstrap/payload privilege split. A design that uses one UID for both trusted Bootstrap and hostile payload must not assume directory names provide isolation.

Sources:
- systemd cgroup delegation: https://github.com/systemd/systemd/blob/main/docs/CGROUP_DELEGATION.md
- systemd resource control, `Delegate=`: https://www.freedesktop.org/software/systemd/man/latest/systemd.resource-control.html

### 3.2 cgroup v2 migration depends on destination and common-ancestor permissions

The kernel's cgroup v2 delegation rules require write permission on the destination `cgroup.procs` and on the `cgroup.procs` file of the nearest common ancestor of source and destination. This is an important escape boundary: a payload must not have write permission on the common ancestor that would allow it to migrate itself out of the payload subtree.

The first process in an unprivileged delegated subtree must be placed there by the delegator. A design must account for this when creating the first payload process; it cannot assume the unprivileged Bootstrap can self-place a process from outside its delegated subtree.

Sources:
- Linux cgroup v2 delegation model and containment rules: https://www.kernel.org/doc/html/latest/admin-guide/cgroup-v2.html
- cgroup v2 migration and delegation details: https://man7.org/linux/man-pages/man7/cgroups.7.html

### 3.3 Pre-execution placement is available, but does not solve authority

Linux `CLONE_INTO_CGROUP` (available since Linux 5.7) can create a child directly in a target cgroup, avoiding a post-start migration window. The caller still has to satisfy the normal cgroup v2 placement permissions. It solves the placement race only; it does not establish safe ownership, credentials, namespaces, or cleanup authority.

Sources:
- clone(2), `CLONE_INTO_CGROUP`: https://man7.org/linux/man-pages/man2/clone.2.html
- Linux cgroup v2 documentation: https://www.kernel.org/doc/html/latest/admin-guide/cgroup-v2.html

### 3.4 systemd can provide an independent lifecycle boundary, subject to integration proof

systemd documents `BindsTo=` with `After=` as a dependency that stops a bound unit when its required unit becomes inactive, including unexpected service failure. `KillMode=control-group` kills remaining processes in a unit's cgroup when the unit is stopped.

This makes a per-runtime transient service bound to the Host service a candidate for independent owner-death cleanup. It is not yet an accepted implementation: the exact D-Bus unit creation, dependency wiring, process placement, stop ordering, and kernel-confirmed empty-state evidence must be exercised in integration tests.

Sources:
- systemd unit dependencies, `BindsTo=`: https://www.freedesktop.org/software/systemd/man/latest/systemd.unit.html
- systemd kill procedure, `KillMode=`: https://www.freedesktop.org/software/systemd/man/latest/systemd.kill.html

## 4. Candidate authority model to validate

The next implementation design must preserve these separate authorities:

| Principal | Required authority | Must not have |
|---|---|---|
| systemd manager / trusted Host authority | Create and own outer runtime boundary; terminate it independently; reconcile generations | Reliance on Bootstrap cooperation for outer cleanup |
| trusted Bootstrap identity | Create and terminate only its assigned payload subtree; launch payload into it before execution | Write access to Host-control, service root, runtime-root controls, or sibling runtimes |
| hostile payload identity | Execute within the payload leaf and inherit its resource restrictions | Writable cgroupfs controls, writable common-ancestor `cgroup.procs`, Host IPC/configuration, boundary-control descriptors |

A valid design must also define how the first payload process is placed into the delegated subtree without giving the payload migration authority.

## 5. Feasibility candidates — not yet selected

### Candidate A: service-manager-owned per-runtime unit

Use a manager-created per-runtime transient service as the outer lifecycle boundary, tied to the Host service through `BindsTo=` and `After=`, with `KillMode=control-group`. This could give systemd explicit ownership of the runtime process tree and owner-death stop behavior.

Blocking proof:
- confirm the manager creates the exact unit and dependency graph atomically enough for the launch protocol;
- confirm unexpected Host failure stops the runtime unit;
- confirm systemd kills all remaining runtime processes and the cgroup becomes recursively empty;
- confirm Host can still obtain durable generation evidence and safely reconcile after restart;
- confirm nested Bootstrap/payload delegation remains possible without exposing the outer boundary.

### Candidate B: privileged, narrow delegation broker

Keep the Host-owned outer cgroup but move identity changes and payload subtree delegation behind a narrowly scoped privileged broker. The broker would accept only Host-authenticated runtime identity/generation requests and fixed relative operations; it must never accept arbitrary paths or arbitrary control-file writes.

Blocking proof:
- define the broker's privilege boundary and IPC authentication;
- restrict each operation to one exact runtime generation;
- prove the broker cannot be confused into changing sibling or ancestor cgroups;
- prove broker/service-manager owner-death cleanup;
- test broker crash, Host crash, stale requests, replay, and concurrent generations.

### Candidate C: user/cgroup namespace-based separation

Evaluate whether user namespaces, cgroup namespaces, and a restricted mount namespace can establish the required separation for the named service profile without broad host privileges.

Blocking proof:
- document UID/GID mappings and cgroupfs ownership semantics;
- prove the payload cannot see or write ancestor controls;
- prove the payload cannot obtain a writable cgroupfs mount or inherited descriptor;
- prove the Bootstrap can still terminate only the payload subtree;
- verify behavior on the declared kernel/systemd matrix.

No candidate is approved by this review. Candidate combinations are allowed only if their authority composition is explicit and adversarially tested.

## 6. Required experiments before production code

The feasibility spike must produce reproducible integration evidence for:

1. Exact kernel release, architecture, cgroup v2 mount options, and available controllers.
2. Exact systemd version, unit type, `Delegate=` settings, `User=` identity, and effective delegated ownership.
3. Effective UID/GID and owner/mode of every relevant cgroup directory and control file.
4. Whether a payload process can write:
   - its own `cgroup.procs`;
   - `payload-delegation/cgroup.procs`;
   - `runtime-root/cgroup.procs`;
   - any ancestor or sibling migration control.
5. Whether the payload can access writable cgroupfs through:
   - inherited file descriptors;
   - inherited mount namespace;
   - bind mounts or alternate cgroupfs paths;
   - a newly created namespace.
6. Whether Bootstrap can create a payload leaf and place a process there with `CLONE_INTO_CGROUP` before its first instruction, while the payload cannot migrate out.
7. Whether Bootstrap can kill the payload subtree and remain alive.
8. Whether the independent manager kills the outer runtime subtree after abrupt Host death, including while Bootstrap is hung.
9. Whether startup recovery identifies and removes only the exact stale generation after the manager has confirmed recursive emptiness.

Every experiment must record the kernel, architecture, systemd version, unit properties, UID/GID mapping, cgroup ownership/modes, mount namespace, cgroup namespace, and relevant capability set.

## 7. Decision and implementation gate

**Decision: select Candidate B (narrow privileged delegation broker) as the implementation direction.** This selects the architecture to implement; it does not mean the broker or payload boundary is production-ready.

The first implementation slice adds a peer-authenticated Unix socket protocol. The broker reads UID/GID from kernel `SO_PEERCRED`, resolves a Host-owned runtime binding by exact instance/operation/generation, and exposes only fixed `create-payload` and `kill-payload` operations. Requests cannot carry cgroup paths or arbitrary control-file operations. Strict decoding rejects unknown fields, trailing values, and oversized requests.

The protocol slice now includes a SQLite-backed resolver that requires the exact current READY systemd-service generation, matching operation and Host session, a live delegated systemd unit with all required controllers, and Bootstrap UID/GID from trusted Host configuration. It is intentionally not connected to Runtime Start and does not itself establish cgroup permissions, payload launch placement, or independent cleanup. The following implementation gates remain mandatory before payload activation:

The current Host service delegation model has not demonstrated a distinct Bootstrap identity, an unprivileged payload identity, safe common-ancestor permissions, or independent owner-death cleanup. Applying guessed `chown`/mode changes would be unsafe and could create an escape path.

The next implementation increments must deliver the descriptor-relative cgroup backend, independent systemd-managed broker lifecycle, Bootstrap-to-payload launch/termination path, and adversarial native integration fixtures. Each increment must include implementation, tests, and documentation in the same cohesive PR; a protocol-only result must not be represented as completed payload delegation.

Until then:
- existing runtime-root provisioning remains a Host-side containment primitive only;
- `payload-delegation` directory creation is structural preparation, not delegation proof;
- Linux Plugin payload activation remains unsupported and deny-by-default;
- desktop mode remains a separate authority/broker problem;
- no process-group or PID-enumeration fallback is permitted.
