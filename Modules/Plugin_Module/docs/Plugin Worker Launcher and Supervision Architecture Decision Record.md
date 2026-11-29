# Plugin Worker Launcher and Supervision Architecture Decision Record

**ID:** PLR-ADR-0006  
**Status:** Accepted  
**Date:** 2026-11-29  
**Supersedes:** Plugin Worker Launcher and Supervision Decision Review (W15–W27)  
**Related:** PLR-ADR-0003, PLR-ADR-0005

## Context

PLR-ADR-0005 establishes one isolated OS process per active Plugin runtime instance and a bounded, authenticated local IPC protocol. The transport-neutral IPC v1 protocol and authenticated Linux, macOS, and Windows transports are implemented. A concrete host-owned process launcher and supervisor is required to connect lifecycle orchestration to those transports.

The launcher is security-sensitive. Plugin package metadata must never become an arbitrary host command, argument list, environment, or working-directory instruction. The host must launch only the exact immutable verified artifact selected by lifecycle orchestration.

## Decision

The following decisions W15–W27 are accepted.

### W15 — Executable source

The executable is the developer-owned Manifest.EntryPoint from the exact verified and installed package version selected by lifecycle orchestration. It is a package-relative path declaration only, never a command line.

### W16 — Entry-point validation

The host resolves the entry point beneath the immutable installed-version root. It rejects absolute paths, traversal, alternate separators, symlinks, non-regular files, and any path that escapes the selected package root. Resolution must use a confined filesystem boundary and must not trust a path supplied by a caller.

### W17 — Initial executable formats

The first runtime supports native executable files only:
- Linux and macOS: executable regular files for the host platform and architecture.
- Windows: supported native PE executable images (.exe).

Scripts, shell interpreters, command interpreters, DLL loading, dynamic in-process loading, and implicit cross-platform fallback are unsupported. Unsupported entrypoints fail closed with a safe typed error.

### W18 — Argument construction

The host constructs a fixed minimal argument set for the PRIDE worker bootstrap. Manifest-defined arguments, caller-supplied arguments, shell expansion, and arbitrary command strings are prohibited. Only the non-secret IPC endpoint locator and protocol bootstrap version may be supplied through the dedicated bootstrap contract.

### W19 — Environment

The process starts with an empty environment. The host adds only explicitly approved, bounded, non-secret PRIDE runtime variables required for bootstrap. The parent process environment is never inherited. Credentials, bearer tokens, signing keys, database handles/connection strings, and ambient host secrets are prohibited.

### W20 — Working directory

Each runtime instance receives a private host-created working directory. It is separate from the immutable package root and is not shared with other runtime instances. Its creation and cleanup are host-owned and confined to the runtime workspace.

### W21 — Standard streams

stdin is closed. stdout and stderr are captured separately and continuously drained. The supervisor retains at most 64 KiB per stream in bounded ring buffers and records truncation metadata. Excess output is discarded while draining continues. Log consumers cannot block process progress. Raw output is not copied into lifecycle errors or durable lifecycle records.

### W22 — Process-tree ownership

Linux and macOS workers run in a dedicated process group. Windows workers are assigned to a host-owned Job Object. Termination targets the owned group/job and confirms process reaping; it must not rely on a PID alone where PID reuse could target an unrelated process. Production policy must prevent workers from escaping the owned process boundary.

### W23 — Supervision state

Live OS handles, IPC connections, output drainers, and process state are owned by an in-memory host supervisor keyed by the complete immutable RuntimeIdentity. Raw PIDs and OS handles are not durable runtime identity. Durable identity remains Plugin ID, immutable Plugin version, verified artifact SHA-256, and host-generated runtime instance ID.

### W24 — Idempotency and concurrency

Repeated requests with the same operation ID and exact RuntimeIdentity return the existing in-flight/result state. Reuse of an operation ID with a different identity is a conflict. Launch, stop, and terminate are serialized per RuntimeIdentity. Cleanup operations are idempotent.

### W25 — Startup handshake deadline

The default bounded worker startup handshake deadline is 15 seconds. A host may configure a stricter deployment-specific deadline within an explicit bounded range. Timeout, malformed protocol message, protocol mismatch, OS peer mismatch, identity mismatch, or challenge mismatch causes the host to terminate and reap the just-launched process before returning a safe typed failure. Process creation alone never means Running.

### W26 — Graceful shutdown and forced termination

The host sends the existing bounded IPC shutdown message and waits up to 5 seconds for the matching shutdown_ack and confirmed process exit. An acknowledgement without process exit is insufficient to report Stopped. If graceful shutdown times out, the host force-terminates the owned process group/job and waits up to 5 seconds for confirmed reaping. Failure to establish termination returns an outcome-unknown error and preserves the durable runtime identity for recovery.

### W27 — Unexpected process exit

An unexpected exit changes observed runtime health to Failed; it does not change desired state and does not trigger automatic restart. A confirmed Stop/Terminate reports Stopped. Ambiguous process identity, exit, or termination outcomes report Unknown/outcome-unknown and block readiness. Automatic restart remains disabled by default.

## Ownership and boundaries

- Core remains the sole authorization authority.
- Plugin Module owns lifecycle orchestration and calls the SDK-neutral RuntimePort.
- The trusted host owns executable resolution, OS process creation, arguments, environment, working directory, IPC endpoint, process handles, process-tree ownership, output draining, termination, and resource enforcement.
- The worker receives no ambient host authority. It does not receive credentials, database handles, signing keys, Registry tokens, unrestricted filesystem access, or unrestricted network access.
- Process launch and authenticated IPC do not by themselves constitute a sandbox.
- The RuntimePort contract remains SDK-neutral. OS process and IPC types do not enter lifecycle domain or application packages.

## Startup reconciliation

After a host restart, the supervisor may reattach only when it can prove the exact live process and authenticated IPC identity against the persisted RuntimeIdentity. PID, process name, executable path, or socket path alone is insufficient. If safe reattachment cannot be proven, reconciliation returns Unknown and startup remains fail-closed. The host must not launch a duplicate worker as a recovery shortcut.

## Explicitly deferred

This ADR does not define or implement:
- CPU, memory, process-count, wall-clock, or IPC quotas.
- Linux namespaces, seccomp, cgroups, or filesystem/network sandbox policy.
- macOS sandbox profiles or seatbelt policy.
- Windows restricted tokens, AppContainer, or Job Object quota policy beyond process-tree ownership.
- Capability invocation, streaming, bidirectional events, or Agentic Plugin orchestration.
- Production composition of the host RuntimePort and Core authorization dependencies.

These are separate mandatory decisions and implementation gates before production execution is enabled.

## Required implementation and verification

The launcher/supervisor implementation must test:
- Entry-point traversal, absolute path, symlink, special-file, wrong-platform, and non-executable rejection.
- Exact verified Plugin ID/version/digest binding.
- Empty inherited environment, fixed arguments, and absence of shell invocation.
- Authenticated handshake and rejection of wrong PID/UID/instance/version/digest/challenge/protocol.
- Startup timeout and cleanup/reaping for every partial-launch failure.
- Concurrent Start/Stop/Terminate and operation replay.
- stdout/stderr flooding, bounded retention, truncation, and continued draining.
- Graceful shutdown, missing acknowledgement, forced process-tree termination, and reaping.
- Unexpected exit and ambiguous termination outcomes on Linux, macOS, and Windows.

Passing these tests does not authorize production enablement until mandatory OS resource controls, host composition, Core authorization wiring, and adversarial end-to-end verification are complete.
