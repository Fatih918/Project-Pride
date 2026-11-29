# Plugin Worker Process and IPC Architecture Decision Record

**ADR:** PLR-ADR-0005  
**Status:** Accepted  
**Accepted:** 2026-11-29  
**Supersedes:** The proposed options in [Plugin Worker Process and IPC Decision Review](Plugin%20Worker%20Process%20and%20IPC%20Decision%20Review.md)  
**Scope:** Production worker boundary and initial lifecycle/control IPC contract.

## Context

The Plugin Module has a durable lifecycle state machine, an SDK-neutral RuntimePort, Start/Stop orchestration, immutable runtime identity, and fail-closed startup reconciliation. The RuntimePort is still exercised through a fake implementation. Production execution requires a concrete host-owned worker process and authenticated IPC boundary.

This ADR records acceptance of recommendations W1–W14. It does not claim that OS isolation, process adapters, or production worker execution have been implemented.

## Accepted decisions

1. **W1 — Isolation:** one OS process per active Plugin runtime instance. Third-party code never executes in Core or Plugin Module address space.
2. **W2 — Ownership:** trusted host owns process creation, supervision, termination, and reaping. Package entrypoints are validated declarations; Plugins cannot provide arbitrary host commands, arguments, or environment.
3. **W3 — Identity:** host generates a fresh unpredictable instance ID and binds Plugin ID, immutable version, verified SHA-256 artifact digest, and launch generation. Identity is durably bound before process launch side effects. Worker self-assertion is not authoritative.
4. **W4 — Transport:** host-created local IPC only: Unix domain sockets on supported Unix systems and named pipes on Windows. No worker network listener and no loopback TCP fallback.
5. **W5 — Peer authentication:** authenticate the peer with OS process credentials where available and a per-launch host challenge bound to the expected identity. Fail closed where the platform cannot establish the required peer binding. A challenge provides freshness and connection binding; it is not a substitute for OS peer authentication.
6. **W6 — Handshake:** bounded handshake must echo protocol version, Plugin ID, immutable version, instance ID, and artifact digest. Host authenticates the process independently and compares every field before reporting readiness.
7. **W7 — Framing:** versioned, length-prefixed frames with strict size bounds, request IDs, deadlines, cancellation, message-rate limits, and typed errors. No unbounded newline-delimited JSON.
8. **W8 — Authority:** deny by default. Workers receive no ambient credentials, database handles, signing keys, Registry tokens, unrestricted filesystem access, or unrestricted network access. Future authority is explicitly scoped and mediated by host/Core authorization.
9. **W9 — Resources:** CPU, memory, process count, wall-clock, IPC, temporary storage, and output limits are enforced outside the worker at the host/OS boundary. Production runtime is unavailable if mandatory controls are unsupported.
10. **W10 — Output:** host captures stdout/stderr with bounded buffers/pipes, byte and rate limits, truncation, and redaction. The host must continuously drain streams or terminate the worker to prevent pipe backpressure deadlocks.
11. **W11 — Shutdown:** bounded graceful shutdown, then forced termination of the exact process after timeout, followed by process reaping. Unexpected exit changes runtime observation only. Automatic restart is disabled by default.
12. **W12 — Reconciliation:** match persisted identity to the exact host-owned process and authenticated IPC peer. PID, process name, endpoint path, or self-reported identity alone is insufficient. Ambiguity blocks readiness.
13. **W13 — Platform policy:** publish an explicit tested platform capability matrix. Runtime activation is disabled on platforms lacking required IPC authentication, process supervision, or resource controls.
14. **W14 — Initial surface:** initial worker protocol covers handshake, health/readiness, graceful shutdown, and host supervision only. Capability invocation, streaming, bidirectional events, and agent orchestration require separate contracts.

## Initial IPC protocol contract

The first implementation uses a transport-neutral message envelope encoded as JSON inside a binary frame:

- Frame prefix: unsigned 32-bit big-endian payload length.
- Payload: one UTF-8 JSON message.
- Maximum payload: 65,536 bytes. Zero-length and oversized frames are rejected before payload allocation.
- JSON decoding rejects unknown fields, malformed JSON, trailing JSON values, invalid UTF-8, and messages outside the protocol version.
- Initial message types: `hello`, `ready`, `health_check`, `health_status`, `shutdown`, `shutdown_ack`, and `error`.
- Every request/response carries a bounded request ID.
- Runtime identity fields are Plugin ID, immutable Plugin version, host-generated instance ID, and lowercase SHA-256 digest.
- The host challenge is 32 random bytes represented as 64 lowercase hexadecimal characters. The worker echoes it in `ready`; the host compares it in constant time.
- Challenge echo prevents stale-handshake reuse but does not authenticate a peer. OS peer authentication remains mandatory.
- Error messages contain bounded safe error codes only; raw process output, paths, credentials, and adapter error text are prohibited.
- No capability invocation payload is defined in protocol v1.

The 64 KiB frame ceiling is a protocol bound, not a resource-isolation policy. Numeric CPU/memory/process/storage quotas and OS-specific enforcement mechanisms are defined in a separate implementation decision before production enablement.

## Security and lifecycle invariants

- Host owns process identity, readiness, lifecycle state, and termination.
- Process creation alone never means the Plugin is ready.
- Handshake success without OS peer authentication is insufficient.
- Every frame is bounded before allocation and validated before dispatch.
- Worker authority is deny-by-default; secrets are never passed as ambient environment variables.
- Startup reconciliation is observation-only and never launches, stops, or restarts a worker.
- Ambiguous process, IPC, or persistence outcomes fail closed.
- Worker crash does not silently change administrative desired state.
- No automatic restart unless a future explicit policy and authorization contract permit it.
- No production runtime is exposed until mandatory OS resource controls and platform tests pass.

## Implementation sequence

1. Transport-neutral IPC message types, framing, strict decoding, handshake validation, and conformance tests.
2. Host-created local IPC transports and OS peer authentication.
3. Host-owned process launcher, process supervision, stdout/stderr draining, graceful shutdown, termination, and reaping.
4. OS resource-control adapters and explicit platform support matrix.
5. RuntimePort production adapter and host composition behind fail-closed startup readiness.
6. End-to-end adversarial tests for spoofed peers, stale challenges, oversized frames, process races, resource exhaustion, crashes, and shutdown ambiguity.

Each stage is independently reviewed and tested. Passing protocol tests does not imply sandboxing or production readiness.

## Consequences

- Runtime implementations are host-specific adapters behind the existing RuntimePort; Module lifecycle policy remains SDK-neutral.
- Unsupported platforms cannot silently downgrade to weaker transport or isolation.
- The first worker cannot execute capabilities or participate in agent orchestration.
- Production enablement remains blocked until process isolation, peer authentication, resource enforcement, recovery, and host composition are proven together.
