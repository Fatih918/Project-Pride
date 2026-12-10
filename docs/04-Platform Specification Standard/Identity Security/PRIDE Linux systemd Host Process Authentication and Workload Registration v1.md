# PRIDE Linux systemd Host Process Authentication and Workload Registration v1

**Status:** Proposed  
**Version:** 1.0.0  
**Date:** 2026-12-10  
**Scope:** First deployment-profile design for Host-owned workload identity  
**Related:** ADR-015, ADR-016, PRIDE Host Workload Identity Provisioning Contract v1, PLR-LINUX-ADR-0001

This document defines the process-authentication and registration design required before the canonical Host may expose the `pride.identity.v1.WorkloadIdentityService` to workloads in the Linux systemd-service deployment profile. It is a design specification, not a Host implementation or a claim of Linux production readiness.

## 1. Goals and non-goals

### Goals

- Authenticate the actual operating-system process connected to the Host's local workload-identity endpoint.
- Resolve that process to a Host-created, active process-instance registration.
- Bind a process instance to one Host-assigned logical workload identity and issuance policy.
- Prevent caller-controlled PID, UID, workload ID, SPIFFE ID, environment variables, socket metadata, or CSR attributes from selecting an identity.
- Defend against PID reuse, stale registrations, process exit, executable substitution, and unauthorized same-host callers.
- Define fail-closed startup, reconnect, shutdown, and Host-restart behavior for the first supported profile.

### Non-goals

- Implement the canonical Host executable or select its Go module/package location.
- Implement a CA, issuer, SPIRE, HSM, or KMS.
- Change the wire schema in `contracts/pride/identity/v1/identity.proto`.
- Define Windows, macOS, Linux desktop, or generic Linux authentication.
- Replace Plugin Module's existing runtime registration and containment contracts.
- Grant Core authorization or capability permissions. Workload identity authenticates a workload; Core policy decides what that workload may do.

## 2. First deployment profile

The first profile is **Linux systemd-managed Host service** only.

The accepted Linux deployment direction supports both systemd service and desktop experiences, but the existing Linux deployment decision explicitly makes them separate feasibility profiles. The systemd service profile is the first identity-authentication target because the repository already contains systemd Host placement, startup ordering, cgroup v2 inspection, process-generation verification, and recovery integration foundations.

This selection does not approve Plugin runtime activation. Plugin containment remains governed by its own named-profile acceptance gates. It also does not make Linux desktop eligible for Host workload identity provisioning.

Profile assumptions to validate before implementation:

- The canonical Host service runs with the privileged authority accepted for this systemd profile.
- Workload processes run without Host privileges.
- The Host owns workload launch, process registration, endpoint creation, and process-lifecycle reconciliation.
- The Host has a private, root-owned local state directory and a protected Unix-domain socket endpoint.
- The systemd unit's exact delegation and cgroup layout are verified from live manager/kernel evidence, never inferred from the presence of systemd.

If any assumption cannot be established, the profile is unavailable and identity provisioning remains closed.

## 3. Security model and trust anchors

The Host's trust decision is based on a conjunction of independently obtained evidence:

1. **Connection peer evidence:** kernel-supplied Unix-domain socket peer credentials captured from the accepted connection (PID, effective UID, effective GID).
2. **Host launch evidence:** a Host-created process-instance record created only by the trusted launcher path.
3. **Process-instance evidence:** a live process handle where supported (Linux pidfd), plus boot identity and process start-time/generation checks.
4. **Executable evidence:** an identity for the launched executable/artifact, validated against Host-owned launch policy. A path string supplied by the process is never sufficient.
5. **Placement evidence:** the process is observed in the exact Host-assigned cgroup generation for that workload. Cgroup membership is supporting evidence, not a standalone identity.
6. **Endpoint evidence:** the socket is Host-created under a private directory with verified ownership, permissions, and no symlink/path substitution.

No single item is sufficient by itself. In particular, UID/GID, PID, executable path, cgroup membership, socket path, or SPIFFE ID alone must not authorize a workload.

The Host must obtain peer credentials from the accepted socket itself. It must not accept a PID, UID, GID, workload ID, process path, cgroup path, or identity value from an RPC field or caller metadata as a substitute.

## 4. Host-owned workload and process-instance records

Separate the durable logical workload registration from the ephemeral process instance.

### 4.1 Logical workload registration

A logical registration is created or enabled only by trusted Host configuration/administration. It contains at minimum:

- Host-generated opaque workload registration ID.
- Host-assigned workload class and canonical SPIFFE URI.
- Enabled/disabled state and registration revision.
- Allowed executable artifact identity or launch policy reference.
- Expected OS principal policy (UID/GID or a stronger profile-specific principal binding).
- Dedicated cgroup placement policy/reference.
- Permitted identity operations and credential issuance policy.
- Creation, update, disablement, and audit metadata.

The workload cannot create, modify, enable, or select its own registration. This document does not define a public administrative API.

### 4.2 Process-instance registration

Each launch creates a new ephemeral process-instance record containing:

- Unique Host-generated process-instance ID and launch generation.
- Parent logical workload registration ID and revision.
- Host boot ID.
- Kernel process identifier captured from the trusted launch result.
- Process start-time/generation evidence.
- A retained process handle (pidfd where available and supported by the implementation).
- Observed effective UID/GID.
- Verified executable artifact identity.
- Exact cgroup generation identity (Host-owned cgroup path plus stable filesystem/inode identity where available).
- Launch timestamp and lifecycle state.
- Last successful peer-authentication and reconciliation metadata.

The record must not be reconstructed from a caller request. A persisted process-instance record from an earlier Host boot is never active merely because its PID still exists.

### 4.3 Lifecycle states

The minimum state machine is:

`Prepared → Starting → Active → Draining → Exited`

Any authentication or reconciliation failure transitions the process instance to `Rejected` or `Revoked`. Terminal states cannot return to `Active`; a new launch creates a new process-instance ID and generation.

- `Prepared`: logical registration and launch policy validated; no process exists.
- `Starting`: Host launcher has initiated the process but has not completed all identity and placement checks.
- `Active`: process handle, process generation, executable, OS principal, and cgroup placement are verified.
- `Draining`: Host stops accepting new identity operations and coordinates shutdown.
- `Exited`: process exit has been observed and the binding is invalidated.
- `Rejected`: launch or verification did not satisfy policy.
- `Revoked`: Host explicitly invalidated the process binding or logical registration.

Only `Active` process instances may authenticate to the provisioning service.

## 5. Launch and registration sequence

The Host must own the complete launch path. The initial design sequence is:

1. Load an enabled logical workload registration from Host-owned configuration/state.
2. Validate the workload's executable artifact identity and launch policy.
3. Allocate a new process-instance ID and generation; persist `Prepared`.
4. Create or verify the workload's dedicated cgroup beneath the verified systemd Host control hierarchy. Do not accept a cgroup path from the workload.
5. Start the process through a trusted launcher that can bind process creation to the Host's retained process handle. Prefer an atomic pidfd-producing launch primitive where available; do not rely on an unprotected PID lookup as the sole process handle.
6. Record kernel process identity, boot ID, process generation, effective UID/GID, executable identity, and exact cgroup generation. Transition through `Starting`.
7. Verify that the process is in the intended cgroup and runs under the expected unprivileged principal before exposing its identity endpoint.
8. Atomically publish the process-instance record as `Active`.
9. Only then allow the process to connect to the Host workload-identity endpoint.

If any step is inconclusive or fails, the Host must not publish the process as active, must not issue a credential, and must terminate or quarantine the partially started process according to the launch-recovery policy.

The exact launch primitive and cgroup arrangement require implementation-level feasibility tests. This specification does not assert that the current Plugin Module launch APIs can be reused directly for all Host workloads.

## 6. Connection authentication algorithm

The Host authenticates each accepted local IPC connection before dispatching any provisioning RPC.

1. Accept a connection only on the Host-owned Unix-domain socket.
2. Obtain kernel peer credentials from the accepted connection (Linux `SO_PEERCRED` semantics).
3. Resolve the peer PID to exactly one currently `Active` process-instance record. Zero or multiple matches are rejected.
4. Require the peer UID/GID to match the registration's expected OS principal policy.
5. Verify the retained process handle is still alive and refers to the same process instance.
6. Re-check boot ID and process start-time/generation to defend against stale PID records and PID reuse.
7. Verify executable artifact identity against the Host-owned launch record.
8. Verify the process remains in the exact registered cgroup generation. A cgroup snapshot is time-bounded evidence; the implementation must minimize the observation window and fail closed on uncertainty.
9. Re-check that the logical registration and process-instance state/revision remain enabled and active.
10. Bind the authenticated process-instance ID and logical workload ID to the connection context. Every RPC on that connection uses this immutable Host-derived context.

If any check fails, reject the connection before calling the issuer or returning trust material. Do not fall back to caller-provided identity claims, plaintext TCP, a shared default identity, or a weaker process check.

A process that forks a child does not automatically delegate its identity. Child processes require explicit Host registration under a separately defined child-process policy. The initial v1 profile should authorize only the registered process instance.

## 7. PID reuse, exec, and process mutation

- PID is a locator, not a durable identity.
- The Host must bind the connection peer PID to a Host-created process-instance record and a process-generation check.
- The implementation should retain a pidfd or equivalent kernel process handle from launch through process exit. If atomic handle acquisition cannot be guaranteed, the implementation must document and test the race window and use independent generation checks; it must not claim pidfd-grade guarantees without evidence.
- A process exit invalidates its process-instance registration. A later process reusing the same PID cannot inherit the old registration.
- Executable replacement or unexpected executable identity change invalidates the registration.
- If the workload is allowed to exec during startup, the Host must define the exact trusted executable transition before activation; arbitrary post-activation exec must not silently preserve identity.
- Process UID/GID changes, unexpected cgroup migration, or loss of process-handle verification invalidate the binding.
- A stale process handle, inaccessible procfs evidence, or ambiguous process lookup is `Unknown` and must fail closed; it is not equivalent to process absence or successful verification.

## 8. Unix socket and local IPC boundary

- The endpoint lives under a root-owned private directory; all path components and the socket inode are verified without following symlinks.
- The Host creates, binds, listens, and removes the endpoint. Workloads cannot replace it.
- Directory and socket permissions restrict access to the intended workload principals. Kernel peer authentication remains mandatory even when filesystem ACLs are correct.
- If multiple workload classes share one listener, the Host must resolve each accepted peer to exactly one active registration. Separate per-workload sockets may be used as defense in depth but their path names are not identity proof.
- The endpoint is bound to the active Host instance and deployment profile. Stale socket files and endpoints from another Host generation are rejected and safely reconciled.
- Apply bounded message sizes, deadlines, concurrency limits, and per-workload rate limits as required by the provisioning contract.
- No public or general-purpose TCP provisioning listener is permitted in production v1.

## 9. Host restart and recovery

On every Host restart:

1. Generate/observe the current kernel boot ID.
2. Mark all prior process-instance records inactive unless a separately accepted reattachment protocol can re-prove the exact process handle and all launch invariants. The initial v1 implementation must not reattach.
3. Remove or safely replace stale IPC endpoints only after verifying ownership and file type.
4. Reconcile the systemd unit, Host control cgroup, workload cgroups, and process state.
5. Relaunch only enabled logical workload registrations through the trusted launcher.
6. Create new process-instance IDs/generations and require fresh peer authentication.
7. Do not allow a workload to reuse an old process binding or credential-acquisition idempotency scope across a new process instance unless the provisioning contract explicitly defines that behavior.

Existing certificates remain subject to their certificate validity and trust/revocation policy. Host restart does not extend credential validity or imply a new issuance. The identity service must remain unavailable until process registration and endpoint authentication are ready.

## 10. Relationship to `pride.identity.v1`

This design supplies the Host-side authentication context required by the already defined workload-facing protocol.

- The protobuf service remains language-neutral and unchanged.
- The Host resolves authenticated peer → active process instance → logical workload registration → SPIFFE identity and issuance policy.
- The CSR is validated only after the connection has been authenticated and mapped.
- CSR subject/SAN values never influence registration lookup or identity assignment.
- Private keys remain in the workload.
- Idempotency is scoped to the authenticated logical workload and request content, with process-instance lifecycle constraints enforced by Host policy.
- Core authorization remains a separate decision boundary.

The Host must not expose the provisioning RPC to a peer whose process registration has not reached `Active`.

## 11. Required tests and evidence

### Unit and contract tests

- Unknown peer PID is rejected.
- Peer PID matching zero or multiple active registrations is rejected.
- UID/GID mismatch is rejected.
- Boot ID or process-generation mismatch is rejected.
- Dead pidfd/process handle is rejected.
- Executable identity mismatch is rejected.
- Cgroup generation or membership mismatch is rejected.
- Disabled logical registration or non-active process state is rejected.
- Caller-supplied PID, UID, workload ID, SPIFFE ID, environment variable, socket path, and CSR SAN cannot override Host-derived identity.
- Child process cannot inherit identity without explicit registration.
- Process exit invalidates the binding.
- Host restart invalidates prior process-instance bindings.
- Endpoint symlink substitution, stale socket, wrong owner, and wrong permissions fail closed.
- No issuer call occurs for any unauthenticated or unregistered peer.

### Linux integration and adversarial tests

- Real Unix-domain socket `SO_PEERCRED` is captured from the accepted connection.
- Same-UID unrelated process is rejected unless it has its own active Host launch registration.
- PID reuse cannot inherit a prior registration.
- Process exit/restart during authentication is rejected.
- Process moves out of its assigned cgroup during authentication and is rejected or reported unknown.
- Unexpected exec or credential change invalidates the registration.
- Host crash/restart reconciles stale endpoint and process-instance state safely.
- The exact systemd unit delegation and cgroup placement are verified on a real systemd/cgroup v2 test host.
- All negative cases prove the issuer was not contacted.

Fake process identity tests are useful for deterministic state-machine coverage but do not replace Linux integration tests. No Linux systemd support claim is permitted until the real kernel/systemd suite passes on the declared support matrix.

## 12. Implementation sequence and gates

1. Review and accept this process-authentication design.
2. Define the internal Host process-launch and registration ports without creating a premature Host module or executable.
3. Prototype Linux peer credential capture, retained process handles, process-generation verification, executable identity, and cgroup-generation correlation behind testable adapters.
4. Add real Linux integration and adversarial tests.
5. Implement Host-owned logical workload registry and ephemeral process-instance registry.
6. Implement the `pride.identity.v1` local IPC adapter using the authenticated connection context.
7. Add issuer integration and key-custody policy as a separate accepted design.
8. Integrate AI SDK and AI Module with Host-issued credentials; remove transitional file/environment credential provisioning only after operational E2E evidence.

Each implementation PR must include tests, documentation, and CI updates appropriate to its scope. No production Host executable, root-level placeholder module, CA product selection, or cross-platform support claim is authorized by this design.
