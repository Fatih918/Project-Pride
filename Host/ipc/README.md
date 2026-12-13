# Linux Unix-socket peer evidence

**Scope:** Linux systemd Host credential-lifecycle IPC foundation.  
**Status:** peer evidence capture only; not workload authentication or authorization.

The Host IPC package captures the kernel-reported peer PID/UID/GID from
`SO_PEERCRED` on an accepted Unix-domain socket. It then binds that peer to
procfs observations:

- boot ID plus process start time (process generation);
- effective UID and GID, which must match the kernel socket credentials;
- executable device/inode and SHA-256 digest;
- unified cgroup v2 membership path.

The process generation is sampled before and after the procfs inspection.
A mismatch fails closed. Executable inspection is bounded and checks the
opened file identity against the initial `/proc/<pid>/exe` stat result.

## Security boundary

`PeerEvidence` is a point-in-time evidence snapshot. It is not a workload
identity, registration, authorization decision, or proof that the process
remains alive after capture. The next identity layer must resolve the evidence
against a Host-owned active registration and verify its process generation,
executable identity, expected systemd placement, and registration lifecycle.

The caller must not supply PID, UID, GID, executable digest, or cgroup path as
identity claims. Those values are captured from the kernel/procfs only.
Caller-supplied workload IDs must never be accepted as a substitute.

This package does not yet create or secure the Unix socket, serve gRPC, map
peer evidence to a registration, authorize credential references, or expose
CredentialKeyService. It does not claim desktop, Windows, macOS, or generic
Linux deployment support. The intended deployment profile is Linux under a
verified systemd service unit.

Procfs observations are inherently point-in-time. Process-generation checks
reduce PID-reuse ambiguity but do not replace the future registration resolver
and live systemd/cgroup verification.
