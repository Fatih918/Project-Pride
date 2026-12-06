# Linux systemd delegated containment profile

**Profile ID:** `pride-linux-systemd-delegated-v1`  
**Status:** feasibility contract; not approved for Plugin activation

This profile targets a Host launched as a systemd-managed service. It does not
claim that the presence of systemd, `Delegate=yes`, or cgroup v2 alone is
sufficient for hostile native Plugin containment.

## Required ownership model

The systemd manager owns the service unit and retains lifecycle authority over
the service cgroup. The Host owns one outer runtime cgroup per RuntimeIdentity.
Bootstrap receives authority over only a nested payload subtree. The Plugin
receives no cgroup control descriptor, writable cgroupfs access, or authority
to migrate itself or descendants.

The intended hierarchy is:

```text
systemd manager
└── pride-host.service                 # delegated service subtree
    ├── host-control                  # Host process(es), outside runtime cgroups
    └── runtime-<generation>          # Host-owned outer boundary
        ├── bootstrap                 # trusted Bootstrap
        └── payload-delegation        # delegated only to Bootstrap
            └── payload               # untrusted Plugin + descendants
```

The path topology is checked by `ValidateCgroupV2Layout` before a future mutation layer may consume it. The validator requires `host-control` and `runtime-<generation>` to be distinct direct children of the service root; `bootstrap` and `payload-delegation` to be distinct direct children of the runtime root; and `payload` to be a direct child of the delegation boundary. It rejects relative, unclean, aliased, and incorrectly nested paths. This is structural preflight only: it does not inspect the live cgroup filesystem, prove ownership or delegated write access, place processes, or establish cleanup semantics.\n\nThe exact layout must be reconciled with cgroup v2's no-internal-process rule.
The Host must not enable domain controllers in a non-root cgroup that still
contains processes. The implementation must establish a valid control/leaf
layout before enabling controllers or launching Bootstrap. It must not move
processes after untrusted code starts.

## systemd contract

A production implementation must verify, rather than infer, all of the
following from the actual service manager and kernel:

1. Exact unit identity and manager ownership.
2. Explicit delegation of the service subtree and the required controllers.
3. The Host can create and manage runtime outer boundaries without writing
   outside its delegated subtree.
4. Bootstrap can manage only the payload subtree; it cannot modify or remove
   the Host-owned outer boundary.
5. The Plugin cannot access cgroup control files, inherited control FDs, or
   ancestor membership interfaces.
6. Bootstrap and payload placement is complete before their respective first
   instruction that can create descendants.
7. systemd retains ownership after Host failure and reliably terminates the
   complete unit subtree, including nested runtime cgroups.
8. Resource and authority policies are configured and read back before
   payload activation.

A configured unit property is not proof that the resulting runtime state has
the expected ownership and behavior. A successful cgroup write is not proof
of isolation. The integration must inspect effective kernel state and run
adversarial tests.

## Feasibility evaluator

`EvaluateSystemdFeasibility` combines read-only cgroup discovery with
independently supplied, trusted service-manager evidence. It classifies each
requirement as:
- `ready-for-implementation`: all listed facts have been verified;
- `blocked`: at least one requirement is known to be unavailable;
- `insufficient-evidence`: at least one requirement remains unknown.

The evaluator is diagnostic only. It never authorizes runtime activation.
A ready result is a gate to implement and adversarially test the profile, not
a declaration that the profile is production-safe.

## Mandatory evidence gates

| Requirement | Evidence required |
|---|---|
| cgroup v2 and path | Resolved unified hierarchy and actual Host unit cgroup |
| Controllers | cpu, memory, pids, io available for the intended descendants |
| cgroup.kill | Present and behavior-tested for the supported kernel baseline |
| Unit identity | Verified systemd unit identity from trusted manager integration |
| Delegation | Effective delegated controller and write authority, not unit-file intent |
| Outer boundary | Host can create, retain, and terminate exact runtime subtree |
| Inner boundary | Bootstrap controls only its payload subtree |
| Pre-execution placement | Kernel-backed placement before Bootstrap/payload can execute |
| Owner-death cleanup | Host crash leaves systemd able to terminate complete runtime subtree |
| Payload isolation | No payload-visible cgroup authority or control descriptors |
| Resource/authority policy | Limits and namespace/filesystem/network/syscall policy read back and verified |

## Explicit non-goals of this phase

This profile does not:
- write cgroup control files or change ownership;
- create a service unit or install a privileged broker;
- launch or migrate processes;
- implement a systemd D-Bus client;
- approve desktop mode;
- authorize Plugin activation.

No fallback to process groups, PID enumeration, or post-start migration is allowed.
