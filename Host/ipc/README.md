# Linux Unix-domain socket and peer evidence

**Scope:** Linux systemd Host credential-lifecycle IPC foundation.  
**Status:** restricted socket listener and peer-evidence capture are implemented; gRPC serving and per-request identity binding remain open.

## Socket provisioning

`ListenCredentialSocket` creates a local Unix-domain socket inside a
pre-provisioned directory. The directory must already exist, resolve without
symlink components, match the configured owner UID and client group GID, be
owner-writable and group-traversable, and not be group-writable or accessible
to world. The listener does not create or repair directories.

A production deployment should provision a root-owned directory with a
dedicated client group, such as `root:pride-ai` mode `0750`, and create the
socket as `root:pride-ai` mode `0660`. The listener refuses every pre-existing
path, including stale sockets. On close it removes the socket only if the path
still identifies the same device/inode created by that listener.

The listener does not expose TCP and does not serve gRPC. It is filesystem and
accept-loop plumbing only.

## Peer evidence

The Host IPC package captures the kernel-reported peer PID/UID/GID from
`SO_PEERCRED` on an accepted Unix-domain socket. It then binds that peer to
procfs observations:

- boot ID plus process start time (process generation);
- effective UID and GID, which must match the kernel socket credentials;
- executable device/inode and SHA-256 digest;
- unified cgroup v2 membership path.

The process generation and effective IDs are sampled before and after procfs
inspection. A mismatch fails closed. Executable inspection is bounded and
checks the opened file identity against the initial `/proc/<pid>/exe` stat.

## Security boundary

`PeerEvidence` is a point-in-time snapshot. It is not a workload identity,
registration, authorization decision, or proof that the process remains alive
after capture. The Host identity registry resolves evidence against an active
Host-owned registration. The authorization layer then checks the exact
installation, workload, purpose, and credential reference.

The caller must not supply PID, UID, GID, executable digest, cgroup path, or
workload identity as authoritative claims. Those values must be derived from
kernel/procfs evidence and the Host registry.

The next transport layer must capture peer evidence on each accepted
connection, resolve it to a registered principal, and bind that principal to
every RPC on that connection before calling `credentialkeys.Service`. No
public TCP or unauthenticated loopback fallback is permitted.

This is Linux-only and does not claim desktop, Windows, macOS, or generic Linux
deployment readiness. The intended deployment profile is Linux under a
verified systemd service unit. The listener itself does not verify that the
configured directory or peer cgroup is owned by the expected systemd unit.
