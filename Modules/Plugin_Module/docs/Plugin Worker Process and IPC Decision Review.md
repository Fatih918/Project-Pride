# Plugin Worker Process and IPC Decision Review

**Status:** Superseded — W1–W14 accepted in [PLR-ADR-0005](Plugin%20Worker%20Process%20and%20IPC%20Architecture%20Decision%20Record.md)  
**Scope:** Historical decision review. The accepted ADR is authoritative; this document is retained as the record of the reviewed alternatives.

## Context

The Plugin Module now has durable lifecycle intent, Start/Stop orchestration through an SDK-neutral `RuntimePort`, immutable runtime identity, and startup reconciliation. The current RuntimePort is still a test boundary. The next step is to define the production worker-process and host/worker IPC contract before implementing an operating-system process adapter.

The existing runtime architecture remains authoritative:
- Third-party Plugin code must not execute inside Core or the Plugin Module process.
- A process boundary alone is not a complete sandbox.
- Core remains the authorization authority.
- Runtime identity is bound to Plugin ID, immutable version, verified artifact digest, and host-generated instance ID.
- Startup reconciliation must not implicitly launch, stop, or restart workers.
- Resource and capability enforcement must fail closed when required controls are unavailable.

## Decisions for review

### W1 — Worker isolation boundary

**Recommendation: A.** Run each active runtime instance in a separate operating-system process, outside the Core and Plugin Module process.

- A. One worker process per active runtime instance.
- B. Shared worker process hosting multiple Plugin instances.
- C. In-process loading.

Option C conflicts with the accepted out-of-process architecture and is not recommended. Option B weakens fault and resource isolation.

### W2 — Process ownership

**Recommendation: A.** The trusted host owns process creation, supervision, termination, and reaping. Plugin packages provide an entrypoint declaration but cannot choose arbitrary host process arguments or environment variables.

- A. Host-owned process launcher with validated package entrypoint.
- B. Plugin-supplied executable command and unrestricted arguments.
- C. External runtime daemon owns all process lifecycle.

### W3 — Worker launch identity

**Recommendation: A.** The host creates a fresh, unguessable instance ID for every launch and binds it to Plugin ID, immutable version, verified artifact digest, and a launch generation. The identity is persisted before external launch side effects.

- A. Bind all fields and persist before launch.
- B. Bind Plugin ID/version only.
- C. Let the worker self-assert its identity.

Worker-provided identity is never authoritative without host-side verification.

### W4 — IPC transport

**Recommendation: A.** Use host-created local IPC only: Unix domain sockets on supported Unix systems and named pipes on Windows. Do not expose a worker listener on a network interface.

- A. Host-created local IPC endpoint.
- B. Loopback TCP.
- C. Worker-created local IPC endpoint.

Platform adapters may differ, but the logical protocol must remain transport-neutral.

### W5 — IPC peer authentication

**Recommendation: A.** Authenticate the connected peer using operating-system peer credentials where available, plus a per-launch host-generated challenge bound to the expected runtime identity. Fail closed if the platform cannot establish the required peer binding.

- A. OS peer identity + per-launch challenge.
- B. Per-launch bearer token only.
- C. Trust local endpoint path/pipe name only.

The challenge must not be logged, persisted as a reusable credential, or exposed to Plugin APIs.

### W6 — Handshake

**Recommendation: A.** Require a bounded handshake before treating a worker as ready. The worker must echo the protocol version, Plugin ID, immutable version, instance ID, and artifact digest expected by the host. The host independently authenticates the process and validates every field.

- A. Exact identity-bound handshake.
- B. Plugin ID/version handshake only.
- C. No handshake; process creation implies readiness.

Handshake success is necessary but not sufficient for capability authorization.

### W7 — Protocol framing and bounds

**Recommendation: A.** Define a versioned, length-prefixed frame format with strict maximum frame size, message count/rate bounds, request IDs, deadlines, cancellation semantics, and typed errors.

- A. Bounded framed protocol.
- B. Unbounded newline-delimited JSON.
- C. Transport-native RPC framework without a shared protocol contract.

Initial protocol scope should be handshake and host control only. Capability invocation is a later decision.

### W8 — Worker authority

**Recommendation: A.** Workers receive no ambient credentials, database handles, signing keys, Registry tokens, unrestricted filesystem access, or unrestricted network access. Any future capability is explicitly scoped and mediated by the host/Core authorization boundary.

- A. Deny-by-default host-mediated authority.
- B. Inherit selected host environment and credentials.
- C. Broad worker permissions with Plugin-level self-governance.

### W9 — Resource enforcement

**Recommendation: A.** Enforce CPU, memory, process count, wall-clock, IPC, temporary-storage, and output limits at the host/OS boundary. Do not report a production runtime as isolated when mandatory controls are unavailable.

- A. OS-enforced limits; fail closed if unavailable.
- B. Best-effort application-level monitoring.
- C. No limits in the first production runtime.

Exact cross-platform mechanisms and numeric defaults should be specified separately after this decision.

### W10 — Standard output and error

**Recommendation: A.** Capture stdout/stderr through bounded pipes or equivalent host-owned channels. Apply byte/rate limits, truncation policy, and redaction; never allow a worker to block indefinitely by filling an unread pipe.

- A. Bounded host capture.
- B. Inherit host console streams.
- C. Discard all output.

### W11 — Shutdown and crash handling

**Recommendation: A.** Stop sends a bounded graceful-shutdown request, then terminates the exact process after timeout, and always reaps it. Unexpected exit updates observation only; it does not change desired state or trigger automatic restart by default.

- A. Graceful request → bounded wait → forced termination → reap.
- B. Immediate forced termination.
- C. Unbounded graceful wait.

### W12 — Startup reconciliation

**Recommendation: A.** Reconcile persisted runtime identity against the exact host-owned process and authenticated IPC identity. Never attach to a process based only on PID, process name, or endpoint path. If identity cannot be proven, report an ambiguous observation and block readiness.

- A. Exact process + authenticated IPC identity.
- B. PID existence check.
- C. Relaunch when the old process cannot be found.

### W13 — Platform support policy

**Recommendation: A.** Define a platform capability matrix. A host may enable Plugin runtime only on platforms where the required IPC authentication, process supervision, and resource controls are implemented and tested. Unsupported platforms fail closed.

- A. Explicit tested platform matrix.
- B. Best-effort portability with degraded isolation.
- C. Linux-only implementation with no declared support contract.

### W14 — Initial execution surface

**Recommendation: A.** The first worker protocol supports only startup handshake, health/readiness, graceful shutdown, and host supervision. Plugin capability invocation, streaming, bidirectional events, and agent orchestration remain deferred until their contracts are separately specified.

- A. Minimal lifecycle/control protocol.
- B. Include request/response capability invocation immediately.
- C. Include a general-purpose agent protocol immediately.

## Required invariants

1. No third-party Plugin code executes in Core or Plugin Module address space.
2. The host—not the worker—owns runtime identity and readiness decisions.
3. A PID, process name, socket path, or self-reported Plugin ID is never sufficient authentication.
4. Every IPC message is bounded and validated before allocation or dispatch.
5. No ambient secrets or unrestricted host authority cross the worker boundary.
6. Resource isolation is enforced outside the untrusted worker process.
7. Startup reconciliation never starts, stops, or restarts a worker.
8. Ambiguous process or IPC identity fails closed and blocks readiness.
9. Unexpected worker exit does not silently change administrative desired state.
10. Automatic restart remains disabled unless a future explicit policy authorizes it.

## Deferred work

- Concrete OS process launcher and platform adapters.
- Unix domain socket and Windows named-pipe implementations.
- Authenticated handshake and framed IPC implementation.
- Sandbox/resource-control implementation and numeric policy.
- Worker package entrypoint schema and executable packaging rules.
- Runtime health protocol, capability invocation protocol, and streaming.
- Production host composition and end-to-end security testing.

## Decision outcome

The owner approved the recommended A option for W1–W14 on 2026-11-29. The accepted decisions are recorded in [PLR-ADR-0005](Plugin%20Worker%20Process%20and%20IPC%20Architecture%20Decision%20Record.md). Implementation proceeds in stages. No production Plugin execution is enabled before the security and cross-platform gates pass.
