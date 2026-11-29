# Plugin Worker Launcher and Supervision Decision Review

**Status:** Superseded — accepted as PLR-ADR-0006 on 2026-11-29  
**Scope:** Concrete host-owned process launch, supervision, output capture, and bounded shutdown for the first isolated Plugin worker.  
**Related ADR:** PLR-ADR-0005 — Plugin Worker Process and IPC Architecture Decision Record

## 1. Purpose

PLR-ADR-0005 establishes one OS process per active runtime instance, host-owned process supervision, authenticated local IPC, deny-by-default authority, bounded output, and bounded shutdown. The transport-neutral protocol and authenticated Linux, macOS, and Windows transports now exist.

The next implementation must connect those transports to a real process without allowing package metadata to become an arbitrary host command. This review proposes concrete decisions for the first production-oriented launcher and supervisor. It does not enable production execution or define OS sandbox/resource quotas.

## 2. Non-negotiable invariants

- The host launches only the exact immutable verified artifact selected by lifecycle orchestration.
- A worker process is never launched from an unverified, mutable, or caller-supplied path.
- The host owns executable resolution, arguments, environment, working directory, IPC endpoint, process handle, and termination.
- No shell, command interpreter, arbitrary executable override, arbitrary argument list, inherited secret environment, or ambient credential is permitted.
- Process creation is not readiness. Start succeeds only after OS peer authentication and the complete bounded IPC handshake.
- The host drains stdout and stderr continuously, even when output is discarded.
- Shutdown is bounded; forced termination targets the exact owned process tree and is followed by reaping.
- Unexpected exit changes observed runtime health only. It does not rewrite desired state or trigger automatic restart.
- Ambiguous process identity or termination outcome fails closed.
- The RuntimePort remains the only lifecycle-facing boundary. Process and IPC implementation details stay outside the lifecycle domain.

## 3. Decision table

| ID | Decision | Recommended option |
|---|---|---|
| W15 | Executable source | Use the developer-owned Manifest.EntryPoint from the exact verified and installed package. Treat it only as a package-relative declaration, never as a command line. |
| W16 | Entry-point validation | Require a canonical package-relative path; reject absolute paths, traversal, alternate separators, symlinks, non-regular files, and paths escaping the immutable installed-version root. |
| W17 | Initial executable formats | Launch native executable files only. Linux/macOS require an executable regular file; Windows requires a .exe image. Script interpreters, shell commands, DLL loading, and dynamic in-process loading are out of scope. |
| W18 | Argument construction | The host constructs a fixed minimal argument set for the PRIDE worker bootstrap. No Manifest-defined arguments, shell expansion, or caller-supplied arguments. The IPC endpoint is passed through one dedicated non-secret bootstrap argument or environment key. |
| W19 | Environment | Start with an empty environment and add only explicitly approved non-secret PRIDE runtime variables. Never inherit the host environment or pass credentials, tokens, signing keys, or database connection data. |
| W20 | Working directory | Create one private per-instance working directory under the host-owned runtime workspace. It is not the package root and is not shared with other instances. |
| W21 | Standard streams | Close stdin. Pipe stdout and stderr separately. Continuously drain both streams; retain only a bounded 64 KiB ring buffer per stream and record truncation counters. Never block process progress on log consumers. |
| W22 | Process-tree ownership | Create a dedicated process group on Linux/macOS and a Windows Job Object on Windows. Termination applies to the owned group/job, not a PID reused by another process. Workers may not escape the job/group in the production policy. |
| W23 | Supervision state | Keep live OS handles and process state in a host-owned in-memory supervisor keyed by the full immutable RuntimeIdentity. Do not persist raw PIDs or handles as durable identity. |
| W24 | Idempotency and concurrency | Same operation ID plus exact RuntimeIdentity returns the existing in-flight/result state. Reuse with a different identity is a conflict. Serialize launch/stop/terminate per RuntimeIdentity. |
| W25 | Startup handshake deadline | Use a configurable bounded deadline with a conservative default of 15 seconds. Timeout, malformed message, protocol mismatch, peer mismatch, or identity mismatch terminates and reaps the just-launched process before returning a safe typed failure. |
| W26 | Graceful shutdown | Send the existing bounded shutdown message; wait up to 5 seconds for shutdown_ack and process exit. If the deadline expires, force-terminate the owned process tree, then wait up to 5 seconds to reap. |
| W27 | Unexpected process exit | Report Failed for an unexpected exit while desired state remains unchanged. Do not auto-restart. A confirmed completed Stop/Terminate reports Stopped; uncertainty reports Unknown/outcome-unknown and blocks readiness. |

## 4. Detailed contract

### 4.1 Executable resolution

The launcher receives a typed launch request produced from a verified installed-version record. It must not accept a raw command string.

The entry point is resolved beneath the canonical immutable artifact directory using the confined storage boundary. Resolution must reject symlinks and special files and must verify the final file remains within the selected installed version. The executable is not copied to a mutable shared directory before launch.

The first implementation supports native executable entrypoints only. A package that declares a script, shell command, interpreter, or unsupported binary format is rejected with a safe typed launch error. Cross-platform runtime profiles remain explicit; the host must not silently substitute another platform's executable.

### 4.2 Bootstrap and identity

The host creates the IPC listener and unpredictable endpoint name before process creation. It then starts the exact executable with a fixed host-owned bootstrap contract. The worker receives only the endpoint locator and protocol bootstrap version; the host challenge and expected RuntimeIdentity remain host-owned and are exchanged over the authenticated IPC connection.

The worker's self-reported identity is never authoritative. The host compares the handshake to the identity already persisted by lifecycle orchestration and independently authenticates the OS peer PID/UID or equivalent platform identity.

### 4.3 Process supervision

The supervisor owns the process handle, IPC connection, listener, output drainers, process group/job, and private working directory for the lifetime of the instance. All cleanup paths are idempotent.

The supervisor must continuously wait for process exit and update its observed state. It must not mutate lifecycle desired state. A process exit racing with Start, Stop, or Terminate must be resolved against the exact operation and identity; if the result cannot be established, return a typed unknown outcome rather than guessing.

### 4.4 Output handling

stdout and stderr are untrusted. The supervisor drains them concurrently and stores at most 64 KiB per stream in a bounded ring buffer. Excess bytes are discarded while draining continues; truncation is observable as bounded metadata, not as an unbounded log string. Raw output is not included in RuntimeFailure values or lifecycle persistence.

The implementation must not expose an API that blocks the worker because a log consumer is slow or absent.

### 4.5 Stop and termination

Stop sends the existing IPC shutdown request with a bounded request ID and deadline. It accepts only the matching shutdown acknowledgement, then confirms process exit. Acknowledgement without process exit is not sufficient to report Stopped.

On timeout or an unresponsive worker, the host force-terminates the exact process group/job and waits for process reaping. If the OS cannot confirm termination, return RUNTIME_OUTCOME_UNKNOWN; never clear the durable runtime identity based only on a kill request being issued.

### 4.6 Startup reconciliation

The first supervisor implementation may reattach only when it can prove the exact live process and authenticated IPC identity. It must not use PID, process name, executable path, or socket path alone. If the host cannot safely reattach after restart, it returns Unknown and startup remains fail-closed; it must not launch a duplicate worker as a recovery shortcut.

## 5. Explicitly out of scope

This review does not decide or implement CPU/memory quotas, process-count quotas beyond process-tree ownership, filesystem/network sandbox policy, Windows restricted tokens/AppContainer, Linux namespaces/seccomp/cgroups, macOS sandbox profiles, capability invocation, streaming, bidirectional events, or Agentic Plugin execution. Those require a separate OS resource-control decision and conformance matrix before production enablement.

## 6. Required validation

The implementation must include deterministic tests for:

- Entry-point traversal, absolute path, symlink, special-file, and wrong-platform executable rejection.
- Exact verified Plugin ID/version/digest binding.
- No inherited environment, no arbitrary args, and no shell invocation.
- Authenticated handshake success and rejection of wrong PID, UID, instance ID, version, digest, challenge, or protocol.
- Startup timeout and cleanup/reaping after every partial-launch failure.
- Concurrent Start/Stop/Terminate and idempotent operation replay.
- stdout/stderr flood, bounded retention, truncation, and continued draining.
- Graceful shutdown, missing acknowledgement, forced process-tree termination, and reaping.
- Unexpected exit and ambiguous termination outcomes.
- Platform-specific process behavior on Linux, macOS, and Windows.

Passing these tests is necessary but not sufficient for production enablement; mandatory OS resource controls and host composition remain separate gates.

## 7. Decision outcome

W15–W27 were accepted without changing the recommended options in PLR-ADR-0006. The accepted ADR is normative. The recommendations preserve the PRIDE boundary: Core authorizes, Plugin Module orchestrates lifecycle, and the trusted host owns OS process execution and isolation. No recommendation grants a Plugin control over the host command line or ambient host authority.
