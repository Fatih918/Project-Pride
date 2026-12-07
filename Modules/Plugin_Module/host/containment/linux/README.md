# Linux Host containment discovery

This package performs **read-only, non-activating** discovery for Linux Host
deployment profiles.

The systemd runtime provisioning implementation currently establishes a Host-owned
runtime layout and resource envelope only. Creating `payload-delegation` and
`payload` directories does not prove UID/GID separation, cgroup migration denial,
restricted namespace visibility, or owner-death cleanup. Payload delegation is
not implemented or approved; see [Linux Payload Delegation Feasibility Review](../../docs/Linux%20Payload%20Delegation%20Feasibility%20Review.md).

The caller supplies the deployment mode from trusted Host composition:
- `systemd-service`
- `desktop`

The mode is descriptive and is not proof of systemd delegation or containment.
It must never be populated from Plugin metadata, a Plugin manifest, or a runtime
start request.

The probe reports cgroup v2 mount and process membership evidence, controller
availability, and the presence of `cgroup.kill`. Missing evidence is reported
as unavailable or unknown; unknown is never upgraded to supported.

The probe does not attempt write-access checks and does not open cgroup control files for mutation. Presence of a controller in `cgroup.controllers` means it is advertised as available to descendants at the observed cgroup; it does not prove that the Host can delegate or configure it. Presence of `cgroup.kill` proves only that the control file exists at the observed path.\n\nThe layout inspector also exposes the numeric PIDs directly listed in each
observed `cgroup.procs` file. These are volatile, point-in-time membership
observations for that cgroup only; they do not include descendant cgroups and
do not establish process generation, executable identity, or stable placement.
A PID must be correlated with the existing process-identity verification
mechanism before it can be associated with a durable runtime attachment.
Reading membership never authorizes process termination, migration, or Plugin
activation.

The probe deliberately cannot prove:
- writable delegated controller ownership;
- correct nested Host/Bootstrap cgroup boundaries;
- race-free pre-execution process placement;
- payload inability to migrate or access cgroup controls;
- resource, filesystem, network, namespace, or syscall policy enforcement;
- manager/broker cleanup after Host death.

Consequently, this package never authorizes runtime activation. The existing
deny-by-default RuntimeActivationAuthorizer remains mandatory. systemd and
desktop activation profiles require separate feasibility and adversarial
verification before an authorizer may approve either mode.

The Host composition layer now provides a read-only correlation step for a
durable Linux runtime attachment: it requires the recorded PID to appear in
the payload cgroup snapshot, verifies the full persisted process locator
(generation, effective OS identity, and executable identity), and checks the
payload membership again afterward. Missing membership is not interpreted as
process absence, and identity verification is never attempted for an arbitrary
PID that is not present in the expected payload snapshot. The before/after
observations bound the race but are not atomic; a process could theoretically
move away and back between reads. This result remains diagnostic evidence and
does not authorize activation, termination, or migration.

## Recursive subtree emptiness evidence

`EvaluateCgroupV2Emptiness` interprets a prior read-only layout snapshot for
the Host-owned `runtime-root` and Bootstrap-owned `payload` boundary. It
requires the kernel-reported `cgroup.events: populated 0` state; an empty
direct `cgroup.procs` list is not sufficient because descendants may remain
populated. A reported `populated 1` is unavailable (the subtree is not empty),
and unreadable, malformed, missing, or contradictory evidence remains unknown.

This is a point-in-time observation, not a wait operation or termination
implementation. Callers must obtain a fresh snapshot after the relevant
cleanup action. It does not write `cgroup.kill`, prove who has authority to do
so, establish owner-death cleanup, or authorize activation. In particular,
this evidence must not be substituted for exact process identity verification
or used to infer process absence from a missing PID.


## Cleanup and recovery integration

The Linux `LinuxContainmentEvidenceAdapter` implements the platform-neutral
`runtimeattachment.ContainmentEvidencePort`. It resolves the durable
attachment through a trusted Host-owned `CgroupLayoutResolver`, takes a fresh
read-only cgroup v2 layout snapshot, and maps the recursive runtime-root and
payload observations into the cleanup contract.

Both live cleanup and restart recovery require two independent conditions
before persisting `RELEASED`:

1. The exact persisted process locator is verified as `ProcessAbsent`.
2. Both the runtime-root and payload recursive boundaries report
   `ContainmentEmpty` from a fresh observation.

A populated boundary, unknown/missing evidence, adapter error, or absent
adapter leaves the durable record in `RELEASING`. The adapter performs no
cgroup writes and does not terminate, migrate, or launch processes. The
resolver must not trust paths supplied by Plugin metadata or request payloads.

## Supervisor boundary handle lifetime

The process supervisor retains its OS boundary handle after the worker is reaped.
The wait goroutine records process exit only; it does not close the boundary.
`TerminateAll` likewise terminates and reaps workers without releasing their
boundary handles. The Host must obtain fresh containment evidence and complete
its durable cleanup decision before calling `Supervisor.Forget`, which is the
explicit handle-release point. A boundary close failure leaves the supervisor
ownership record intact so cleanup can be retried.

This lifecycle rule is required for Linux cgroup-FD launch placement and
post-exit containment inspection: closing the cgroup directory FD at process
exit would discard the Host's retained handle before cleanup has verified the
runtime and payload subtrees. This rule does not itself implement cgroup
placement, cgroup termination, or containment verification.

## Pre-execution cgroup v2 launch boundary

`CgroupV2LaunchBoundary` is a Host-owned launch boundary for a trusted cgroup
v2 directory. It opens the target directory without following symlinks in any
path component, verifies the cgroup v2 filesystem, and requires a writable
`cgroup.kill` control file before it can be used.

The boundary configures Go process creation with `SysProcAttr.UseCgroupFD`
and `CgroupFD`, requesting kernel-atomic `CLONE_INTO_CGROUP` placement.
After process creation it verifies that the new PID appears in that exact
directory's `cgroup.procs`. It never migrates a process after start.

Termination writes only to `cgroup.kill`. There is deliberately no PID,
process-group, or recursive userspace-kill fallback. If the kernel, cgroup
filesystem, delegation, permissions, or Go process-creation path cannot
establish the requested boundary, launch/termination fails closed.

The descriptor is retained by `runtimeprocess.Supervisor` until the Host
cleanup coordinator obtains fresh process-absence and recursive-containment
evidence and explicitly calls `Forget`. RuntimePortAdapter no longer releases
the supervisor record or removes the prepared workspace directly from
Stop/Terminate or handshake failure. Workspace removal remains a separate Host
cleanup responsibility and is not implemented by this launch-boundary adapter.

Linux RuntimePortAdapter activation now additionally requires the preparation
port to implement `WorkerLaunchBoundaryProvider`. An authorizer alone is not
sufficient. This prevents the Linux Host workflow from silently using the
legacy process-group launch path.

This is a launch-boundary primitive, not a complete activation profile. It
does not create/delegate cgroups, resolve durable runtime-to-cgroup ownership,
configure controllers, prevent a hostile worker from acquiring cgroup control
authority, or prove systemd-service and desktop deployment readiness. Those
Host-owned preparation and adversarial validation steps remain mandatory
before either Linux deployment mode may authorize activation.

The Host can decorate its worker preparation implementation with
`LinuxWorkerPreparationAdapter`. Its trusted
`BootstrapCgroupPathResolver` must resolve the absolute Bootstrap cgroup path
for the selected runtime from Host-owned deployment and attachment state. The
adapter validates the launch identity against the start request before
resolving the path, then opens the cgroup directory as a retained launch
boundary. The resolver is the integration point for separate
`systemd-service` and `desktop` cgroup layouts; this package does not invent
or assume either layout is delegated.


## Durable Host-owned cgroup bindings

`SQLiteCgroupBindingStore` persists a runtime-to-Bootstrap-cgroup binding separately from Plugin input. Each record binds the full immutable runtime artifact identity, launch operation, Host session, deployment mode, manager unit (systemd only), a relative cgroup path, and a monotonic per-instance generation. The path is relative to a cgroup mount root supplied by trusted Host composition; absolute paths and traversal components are rejected.

A binding is usable only while its latest generation is `READY`. Revocation is revision-checked, and a later generation may be created only after the previous READY binding is revoked. This prevents an old binding from silently becoming current after a retry.

`SQLiteBootstrapCgroupPathResolver` compares the incoming start request with the persisted artifact identity and operation, and requires the binding's Host session to match the current trusted Host session before constructing a path. In `systemd-service` mode it reads the exact live unit through `SystemdUnitReader` and requires an active delegated unit, all required controllers, and a binding below that unit's ControlGroup. In `desktop` mode it requires a separate `DesktopCgroupAuthority` implementation to verify manager ownership and cleanup authority. Missing adapters, stale/revoked bindings, identity mismatch, mode mismatch, or incomplete manager evidence fail closed.

The desktop authority is an interface contract only in this change; no concrete broker implementation is included. The resolver does not create cgroups, delegate controllers, configure resource limits, or authorize runtime activation. The launch-boundary opener still performs no-follow path traversal and cgroup2 filesystem verification before launch.

## Runtime attachment binding revocation

Linux Host composition can install a `LinuxCgroupBindingRevoker` on the
`RuntimeCleanupCoordinator`. The cleanup coordinator invokes this hook only
after it has independently verified exact process absence and fresh recursive
emptiness for both runtime and payload boundaries. The revoker then loads the
latest durable binding and requires an exact match for runtime artifact
identity, launch operation ID, and Host session ID before revision-checked
revocation.

A matching already-revoked binding is accepted as an idempotent cleanup retry.
A missing binding, stale Host session, identity mismatch, store failure, or
revision conflict leaves the attachment in `RELEASING` and retains supervisor
ownership. The revoker does not delete cgroups or release the retained launch
descriptor; those remain separate Host manager and supervisor responsibilities.
The Host must install the revoker during composition before accepting runtime
disconnect callbacks and on the startup recovery coordinator before reconciling
RELEASING records. Both live cleanup and restart recovery retain the attachment
in RELEASING when revocation fails. This hook does not provision a cgroup or
authorize runtime activation.


## Provisioning and durable binding publication

`CgroupBindingProvisioner` defines the Host-side transaction boundary between
an OS-specific cgroup manager and the durable binding store. The manager
receives a Host-generated runtime identity, operation ID, Host session, selected
deployment mode, and monotonic generation; it never receives a cgroup path
from Plugin input. It must create the complete boundary before returning,
read back effective state in `Verify`, and implement generation-scoped,
idempotent removal.

The provisioner publishes a `READY` binding only after provisioning and
verification both succeed. Existing `READY` bindings block a second
provisioning attempt. Verification, cancellation, unsafe manager output, or
binding-persistence failure triggers rollback through the same trusted manager.
If rollback itself fails, the returned error preserves
`ErrCgroupProvisioningRollback`; Host recovery must reconcile the orphaned
generation before another launch can be authorized.

This is an orchestration contract with deterministic fake-manager tests. A
concrete systemd-service manager is now implemented separately: it creates a
generation-scoped runtime topology and applies trusted resource limits. The
desktop broker remains an interface-only implementation gate. Neither manager
path currently configures payload identity isolation or proves cleanup after
Host death. Runtime activation remains deny-by-default.


## systemd delegated controller enablement

The Linux systemd startup composition now performs controller enablement only
after `host-control` has been created and the current Host has been verified
inside it. The mutating operation requires the exact active delegated unit,
the Host's live `/proc/self/cgroup` membership to match that unit's
`host-control` child, and an empty service-root `cgroup.procs` list.

The Host opens the service and Host-control directories without following
symlinks, verifies both are on cgroup v2 and are domain cgroups, confirms the
Host PID remains in Host-control, and checks that `cpu`, `memory`, `pids`,
and `io` are available in `cgroup.controllers`. It writes only missing
controller enables to the service root's `cgroup.subtree_control`, then reads
the kernel state and process membership back. The systemd unit identity is
also re-read after mutation.

This is idempotent and fail-closed. It does not set resource limits, create
runtime cgroups, alter ownership, implement the desktop authority, or approve
runtime activation. The returned controller evidence is a startup prerequisite
only; activation remains deny-by-default.


## systemd runtime cgroup provisioning and resource limits

`SystemdCgroupProvisioningManager` is the first concrete implementation of
`CgroupProvisioningManager`, scoped to the `systemd-service` deployment mode.
It requires the exact active delegated unit, all four delegated controllers,
and a live `/proc/self/cgroup` observation proving that the current Host is
inside that unit's `host-control` child before it mutates the service subtree.

For each runtime generation, the manager derives an opaque deterministic
runtime directory name from the Host-owned instance, operation, generation,
and Host-session identifiers. It creates this topology as a sibling of
`host-control`:

- `runtime-root/` — Host-owned outer resource boundary
- `runtime-root/bootstrap/` — pre-execution Bootstrap launch boundary
- `runtime-root/payload-delegation/` — reserved Bootstrap delegation boundary
- `runtime-root/payload-delegation/payload/` — payload boundary

The manager applies trusted Host-configured `cpu.max`, `memory.max`,
`pids.max`, and per-device `io.max` limits at `runtime-root`. These are
hierarchical ceilings shared by the runtime subtree, not independent per-child
quotas. Resource policy is mandatory and must be supplied by trusted Host
composition; this package does not invent defaults or accept policy from Plugin
input. IO limits identify block devices by kernel major/minor numbers.

Provisioning uses descriptor-relative `mkdirat` and `openat` with
`O_NOFOLLOW`. Verification reads back effective kernel values, checks domain
cgroup types and empty subtree state, and requires writable `cgroup.kill`
controls on both runtime-root and Bootstrap before the durable READY binding
can be published. The exact systemd unit identity is re-read after provisioning
and verification. Generation-scoped removal writes only to that runtime-root's
`cgroup.kill`, waits for recursive emptiness, and removes only the known topology.

This implementation deliberately does not change cgroup ownership or
permissions, enable additional controllers below runtime-root, delegate
payload controls to Bootstrap, or launch/migrate a process. It also does not
implement the desktop broker, owner-death cleanup, resource-policy sourcing,
or end-to-end runtime activation. The activation authorizer remains
deny-by-default; the next gates are payload delegation/authority isolation and
owner-death cleanup proof.


## Runtime Start provisioning gate

`NewSystemdLinuxWorkerPreparationAdapter` is the concrete composition path
for systemd-service Runtime Start. It receives a trusted Host policy
(`HostSessionID`, exact systemd unit, and resource limits), a
`CgroupBindingProvisioner`, and the independently validating Bootstrap path
resolver. On each start attempt it:

1. Derives the request from the immutable Runtime identity and operation ID;
   policy values come only from Host composition.
2. Provisions the generation-scoped runtime subtree, applies limits, verifies
   kernel read-back, and persists the READY binding.
3. Only then delegates executable/workspace/IPC preparation.
4. The launch-boundary provider resolves the just-published binding again and
   opens the exact Bootstrap cgroup for atomic `CLONE_INTO_CGROUP` placement.

If worker preparation or a later pre-execution launch step fails, the adapter
revokes the READY binding and asks the manager to terminate and remove the exact
generation. The manager uses that generation's `cgroup.kill`, waits for the
complete subtree to become empty, and then removes only the Host-derived
generation path. Failed removal leaves a durable REVOKED-but-not-REMOVED
binding; the provisioner blocks a new generation until removal succeeds and
is recorded. The binding
schema migration adds this removal evidence without rewriting existing
generation history.

The Linux RuntimePortAdapter now invokes `ReleaseWorker` on preparation,
descriptor-validation, boundary-resolution, and process-launch failures. If
cleanup cannot prove and remove the unlaunched cgroup, Runtime Start reports
`OUTCOME_UNKNOWN` rather than a clean start rejection.

Runtime cleanup after a running worker has exited follows the same ordering:
fresh containment emptiness, binding revocation, manager-owned cgroup removal,
durable REMOVED evidence, then supervisor release and attachment RELEASED.
The Linux binding revoker requires a concrete cgroup provisioning manager.
It removes the exact empty generation after revocation and persists REMOVED
evidence. A failed removal leaves the binding REVOKED but not REMOVED, keeps
cleanup in RELEASING, and blocks the next generation. The systemd manager is
the only concrete manager currently implemented; desktop still needs its
separate trusted broker/authority.

This gate does not authorize activation by itself. The RuntimePortAdapter's
separate activation authorizer remains deny-by-default until all required
payload identity, delegation, and platform containment guarantees are proven.


## Peer-authenticated payload delegation broker (initial implementation)

`PayloadDelegationBroker` introduces a narrow Unix stream protocol for the selected Linux Candidate B authority model. It obtains the connecting process UID/GID from kernel `SO_PEERCRED`, resolves the exact runtime identity, operation ID, and generation through a Host-owned `PayloadBrokerBindingResolver`, and accepts only two fixed operations: `create-payload` and `kill-payload`.

The wire request deliberately has no cgroup path, executable path, PID, file descriptor number, resource policy, or arbitrary control-file operation. Unknown JSON fields, trailing JSON values, oversized requests, unsupported protocol versions, stale generations, and peer UID/GID mismatches fail closed. Each connection handles exactly one request and has a bounded deadline. The broker operation adapter receives only the resolved runtime binding, not caller-selected paths.

This is the protocol/authentication foundation, **not yet a production-ready delegation service**. The SQLite resolver validates READY state, generation, operation, Host session, exact live delegated unit, required controllers, and Host-configured Bootstrap and payload identities. Bootstrap and payload must use distinct non-root UIDs; a shared UID would let hostile payload code modify Bootstrap-owned cgroup controls.

\`SystemdPayloadBrokerOperations\` is the first concrete descriptor-relative cgroup backend for the two fixed actions. \`create-payload\` derives only the generation's fixed \`payload-delegation/payload\` cgroup, requires it to be empty, and transfers ownership of that cgroup directory plus \`cgroup.procs\`, \`cgroup.threads\`, and \`cgroup.subtree_control\` to the trusted Bootstrap UID/GID. It rejects payload-owned controls, group/world-writable targets, and missing owner write/search permissions before mutation. Ownership and permission invariants are read back; partial changes are rolled back, and mixed/ambiguous ownership fails closed. \`cgroup.kill\` is deliberately not delegated. \`kill-payload\` verifies the delegated ownership, writes only to that generation's \`cgroup.kill\`, and waits for kernel \`cgroup.events\`/\`cgroup.procs\` evidence of recursive emptiness. The \`payload-delegation\` parent remains Host-owned, non-writable by Bootstrap/payload, and free of direct processes; the backend rejects an already-delegated or writable parent boundary. Both operations revalidate the exact active delegated systemd unit and derive paths from the Host-resolved binding; no path is accepted from the wire request.

The concrete backend requires an independently trusted broker identity with sufficient authority to change cgroupfs ownership and write \`cgroup.kill\`. The current Host-side listener is not that independently supervised broker process. Bootstrap's use of the delegated subtree, payload credential application, a pre-execution payload launch boundary, broker owner-death cleanup, and startup reconciliation remain separate blocking work. The backend does not transfer a cgroup file descriptor to Bootstrap and does not authorize Runtime Start.

Unit tests cover exact path derivation, identity separation, systemd-unit validation, fixed backend dispatch, and failure propagation. They do not substitute for native cgroup v2 integration tests or adversarial proof that payload processes cannot modify delegated controls.

**Activation remains deny-by-default.** Do not connect this broker protocol to the Runtime Start activation path until the durable resolver, concrete cgroup backend, independent broker lifecycle, payload launch boundary, and native adversarial integration tests are complete.


## Payload broker Unix socket lifecycle (initial Host-side listener)

`PayloadBrokerUnixServer` adds the filesystem Unix-socket lifecycle around the peer-authenticated broker protocol. Host composition must pre-create the socket parent directory; the listener refuses a symlink/non-directory parent, a parent not owned by the configured broker UID, group/world-writable parent permissions, and any pre-existing socket path. It binds the socket before applying the configured broker UID and Bootstrap peer GID, enforces mode `0660`, and reads ownership/type/mode back before returning a usable listener.

The server dispatches one accepted connection at a time. This deliberately bounds concurrent privileged broker operations while the protocol already bounds each request size and connection deadline. Cancellation is observed through a short accept deadline. Close removes the socket only if the path still refers to the exact inode created by this listener; a replacement path is never unlinked.

This is a listener primitive, not an independently supervised broker service. Host composition must still provide a separately managed broker process/unit, ensure the configured parent directory is provisioned securely, coordinate Bootstrap group membership, and implement crash/owner-death cleanup. The listener does not create cgroups, transfer cgroup authority, launch payloads, or authorize Runtime Start.

## Independently supervised systemd payload broker

The Linux deployment now includes `cmd/pride-payload-broker` and the paired `deploy/systemd/pride-payload-broker.socket` / `pride-payload-broker.service` units. The socket unit owns `/run/pride-payload-broker/broker.sock` (root:`pride-bootstrap`, mode `0660`) and passes its listening descriptor to the broker through systemd socket activation. The broker validates `LISTEN_PID`, the exact descriptor count, Unix stream/listening state, socket path, owner, group, and mode before accepting connections. It never unlinks or recreates the systemd-owned socket.

The service is a separate root-owned process and is deliberately **not** bound to the Host service lifetime. It uses a read-only SQLite binding reader, a live systemd D-Bus unit reader pinned to the configured Host unit, and per-request root-owned Host session and runtime identity files. The Host session file is re-read for each request so a Host restart invalidates bindings from the prior session without restarting the broker. The runtime identity map is also re-read for each request and binds credentials to the exact instance and artifact identity. Both files must be regular, root-owned, mode 0600 (or stricter), single-link files; symlinks, group/world permissions, duplicate instance records, shared Bootstrap/payload UIDs, and artifact mismatches are rejected.

The broker process configuration is a root-owned mode-0600 JSON file. `deploy/systemd/payload-broker.example.json` and `payload-broker-identities.example.json` show the expected schema. The installer/Host composition must provision:
- the shared `pride-bootstrap` group and use its numeric GID as `bootstrap_gid`
- the broker config and identity map as root-owned mode-0600 files
- the Host session ID file as a root-owned mode-0600 file, atomically replaced on each Host session start
- the read-only path to the Host cgroup binding database and the exact Host `.service` unit
- the broker executable at `/usr/libexec/pride/pride-payload-broker`, then enable `pride-payload-broker.socket`

The broker service can remain alive when Host exits, but each operation still requires the configured Host unit to be active and the binding's Host session ID to match the current session file. This prevents stale READY bindings from a previous Host session from being used after restart. A missing or unreadable session/identity file denies every request.

This completes the independent process and systemd socket/service lifecycle primitive, **not the full broker-to-Host installation workflow**. Host-side atomic session publication, identity-map reconciliation, installation/upgrade ordering, owner-death cleanup, Bootstrap-side cgroup management, and pre-execution payload launch remain blocking integration work. The service does not authorize Runtime Start. Activation remains deny-by-default.
