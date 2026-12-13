# Linux Unix-domain socket boundary

**Scope:** Linux systemd Host credential-lifecycle IPC foundation.  
**Status:** socket filesystem/listener foundation; no gRPC service is exposed yet.

The IPC package currently provides three separate primitives:

1. `CaptureUnixPeer` captures kernel `SO_PEERCRED` and binds it to procfs
   process-generation, effective UID/GID, executable identity/digest, and
   unified cgroup evidence.
2. The Host identity registry resolves that snapshot to an active Host-owned
   workload registration.
3. `ListenCredentialSocket` creates a local Unix-domain socket inside a
   pre-provisioned, non-group/world-writable directory and applies explicit
   owner/group and `0660` socket permissions.

## Socket provisioning contract

The socket directory must already exist. The listener never creates, repairs,
or recursively changes directory permissions. It rejects symlinked directory
paths, mismatched owner/group, group-writable or world-accessible directories,
and existing socket paths (including stale sockets). A production deployment
should provision a root-owned directory with a dedicated client group, for
example `root:pride-ai` mode `0750`, and create the socket as
`root:pride-ai` mode `0660`.

The listener removes its socket on close only when the path still identifies
the same socket inode it created. It never deletes a pre-existing path.

## Request security boundary

The listener is transport plumbing only. It does not authenticate an RPC,
resolve a workload, authorize a credential reference, or serve gRPC. Every
accepted connection must capture `PeerEvidence`, resolve it through the
Host-owned identity registry, and authorize the exact credential reference
before calling `credentialkeys.Service`. Caller-supplied process/workload
identity fields are never authoritative.

The next transport layer must perform peer capture and registry resolution on
each accepted connection and bind the resolved principal to every RPC on that
connection. It must remain local-only; no public TCP or unauthenticated
loopback listener is permitted.

This is Linux-only and does not claim desktop, Windows, macOS, or generic Linux
deployment readiness.
