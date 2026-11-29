# Plugin Runtime Host Composition and Startup Reattachment Architecture Decision Record

**ADR:** PLR-ADR-0007  
**Status:** Accepted  
**Accepted:** 2026-11-29  
**Supersedes:** Plugin Runtime Host Composition and Startup Reattachment Decision Review (W28–W38)  
**Related:** PLR-ADR-0003, PLR-ADR-0005, PLR-ADR-0006, Plugin Module Production Host Integration Contract

## 1. Context

PLR-ADR-0006 and PR #130 provide a host-owned in-memory process supervisor and connect it to the lifecycle RuntimePort. The Plugin Module persists platform-neutral RuntimeIdentity, but live OS process handles and authenticated IPC connections are held only in memory.

After host restart, the new supervisor cannot infer the state of a previously persisted runtime identity. Returning UNKNOWN and blocking startup is correct. Treating a missing in-memory record as STOPPED, trusting a persisted PID, or launching a duplicate worker would weaken the recovery boundary.

This ADR defines the host-owned durable attachment and reattachment architecture. It does not claim that these mechanisms are implemented and does not enable production Plugin execution.

## 2. Accepted decisions

All decisions W28–W38 are accepted as option A, with the normative constraints below.

### D1 / W28 — Host-owned attachment persistence

OS-specific process and IPC attachment metadata MUST be stored by a host-owned attachment repository, separate from the Plugin Module's domain RuntimeIdentity and lifecycle schema.

The Module RuntimeIdentity remains platform-neutral and consists of the host-generated runtime instance ID, Plugin ID, immutable Plugin version, and verified artifact SHA-256 digest. PIDs, process handles, OS credentials, endpoint paths, and platform-specific process locators MUST NOT be added to the Module domain model.

### D2 / W29 — Process-generation identity

A persisted PID is only a lookup hint. Reattachment MUST validate a kernel-derived process-generation identity, effective OS identity, and expected executable file identity/digest against the live process.

A PID plus process name or executable path is insufficient. A platform that cannot reliably establish process generation and executable identity MUST report the attachment as UNKNOWN and MUST NOT claim reattachment support.

### D3 / W30 — Host-created stable local IPC

The host retains ownership of local IPC. Each runtime instance has a stable, private endpoint locator under its host-owned runtime workspace. After restart, the host may safely recreate the listener and the existing dormant worker may reconnect to that endpoint with bounded backoff.

The endpoint is a locator, never a credential. Network listeners and loopback TCP bearer-token fallbacks are prohibited. Directory ownership, permissions, path confinement, OS peer authentication, and fresh challenge-response remain mandatory.

### D4 / W31 — Fresh reattachment authentication

Every initial connection and reattachment MUST perform a fresh challenge-response over the existing versioned, bounded IPC protocol.

The host MUST independently authenticate the OS peer and compare protocol version, Plugin ID, immutable Plugin version, runtime instance ID, and artifact digest against the persisted RuntimeIdentity and attachment record. Challenges are single-use, generated from a cryptographically secure source, compared in constant time, and never persisted as reusable credentials.

A prior successful handshake is not evidence for a later connection.

### D5 / W32 — Dormant behavior during host disconnection

A worker MUST NOT perform new Plugin work while disconnected from its host. It may remain only in a bounded dormant/bootstrap state and reconnect to the fixed host-owned endpoint using bounded backoff.

The worker MUST NOT retain or exercise host capabilities while disconnected. If reattachment does not occur within the host-configured bounded grace period, the worker MUST exit. If exit cannot be proven, the host records UNKNOWN and blocks readiness.

The grace period is deployment policy; Plugin metadata cannot extend or disable it.

### D6 / W33 — Crash-safe two-phase launch registration

Launch MUST use a durable, fail-closed sequence:

1. Persist a host-owned launch intent, exact RuntimeIdentity, attachment generation, private workspace, and endpoint locator.
2. Launch a dormant bootstrap/runtime process that cannot execute Plugin work.
3. Capture and persist the exact OS process-generation locator and executable identity.
4. Establish OS peer authentication and complete a fresh identity-bound IPC handshake.
5. Obtain current Core authorization for the requested runtime activation.
6. Explicitly release the dormant worker into the authorized runtime state and persist the resulting attachment state.

A crash before the final release MUST leave no Plugin work executing. The bootstrap protocol and host/OS boundary must enforce this property; it MUST NOT rely solely on a cooperative Plugin assertion. The implementation must reconcile the precise bootstrap/Plugin entrypoint packaging with PLR-ADR-0006 before production use. If that separation cannot be enforced, launch remains disabled.

The host MUST NOT spawn a worker and persist its PID afterward. A worker's self-reported Ready message is not authorization to execute.

### D7 / W34 — Platform-specific crash semantics

Platform behavior is explicitly differentiated:

- **Linux and macOS:** reattachment is permitted only if process-generation identity, executable identity, OS peer authentication, and the fresh IPC handshake are all verified. Otherwise the result is UNKNOWN.
- **Windows:** the existing host-owned Job Object with KILL_ON_JOB_CLOSE remains mandatory. Host termination is expected to close the Job Object and terminate its workers. Startup must perform generation-safe verification that the exact prior worker is gone before clearing the attachment. If absence cannot be proven, the result is UNKNOWN.

No platform may silently downgrade to PID-only or unauthenticated reattachment. A platform without the required primitives remains unavailable for runtime activation.

### D8 / W35 — Durable attachment state machine

The host attachment repository MUST persist explicit states:

- Preparing
- Spawned
- Authenticated
- Releasing
- Released
- Unknown

Each record binds the exact RuntimeIdentity, schema version, monotonically increasing attachment generation, platform/host session metadata where available, process-generation locator, executable identity, private workspace and endpoint locators, operation ID, and bounded timestamps.

Attachment state is host execution evidence. It is not a replacement for lifecycle desired state, runtime intent, or runtime observation.

Updates MUST be transactional and generation-checked. The repository MUST prevent duplicate active records for the same RuntimeIdentity or process locator. Stale generations, schema downgrade, identity mismatch, missing mandatory fields, or corrupt records fail closed. Ambiguous records are retained for recovery and diagnosis.

### D9 / W36 — Startup reconciliation

Startup reconciliation MUST compare each persisted runtime identity with its host attachment record, exact process generation, executable identity, OS peer identity, and fresh IPC handshake.

Only authenticated reattachment or generation-safe confirmation that the exact process is absent can produce a terminal observation. Unknown, Starting, Stopping, Failed, missing metadata, corrupt records, identity mismatch, or timeout blocks readiness.

Reconciliation is observation/recovery only. It MUST NOT start, stop, restart, or relaunch workers; change administrative desired state; or reuse an earlier Core authorization decision.

A missing attachment record MUST NOT be interpreted as Stopped. A PID that currently refers to a different process MUST NOT be treated as the old worker.

### D10 / W37 — Stop/Terminate cleanup ordering

The host MUST retain the attachment record until exact process exit is confirmed.

After confirmed exit, cleanup proceeds in this order:
1. close the authenticated IPC connection and listener;
2. reap/forget the exact process and release process supervision resources;
3. release the private workspace and endpoint;
4. mark the attachment Released.

A shutdown acknowledgement alone is insufficient. If termination, reaping, or cleanup is ambiguous, retain the attachment evidence, return a safe typed failure, and block readiness where required. Never delete the attachment record before termination is confirmed.

### D11 / W38 — Authorization on reattachment

Reattachment is not a new Start operation and does not itself authorize Plugin execution. It only proves and restores the host's observation/control channel to a dormant worker.

Old lifecycle authorization evidence MUST NOT be treated as a standing grant. Before any Plugin work resumes, the host MUST obtain current authorization from Core through the established authorization boundary, or through a separately accepted host-controlled continuation contract. Core remains the sole authorization authority.

The worker cannot decide whether it is authorized to resume.

## 3. Host composition boundary

The production host composes and owns the following components:

1. **Host configuration:** validated data root, platform profile, runtime policy, endpoint policy, grace periods, and explicit feature gates.
2. **Verified artifact preparation:** exact immutable installed-version resolution and confined preparation of the required executable/bootstrap material.
3. **Attachment repository:** transactional durable records keyed by exact RuntimeIdentity and generation.
4. **Process identity adapter:** capture and verify process-generation identity, effective OS identity, and executable identity.
5. **IPC endpoint manager:** create/recreate private local endpoints, authenticate OS peers, enforce bounded framing, and perform fresh challenge-response.
6. **Worker supervisor:** own process handles, process group/Job Object, output drainers, shutdown, forced termination, and reaping.
7. **Isolation/resource adapter:** enforce the accepted host/OS resource and isolation policy before Plugin code is released.
8. **RuntimePortAdapter:** compose preparation, supervision, attachment persistence, reattachment, and observation behind the SDK-neutral RuntimePort.
9. **Startup coordinator:** acquire the cross-process recovery lock, recover installation and lifecycle journals, reconcile worker attachments, and only then expose discovery/readiness.
10. **Shutdown coordinator:** stop accepting new operations, drain in-flight operations, apply the accepted worker shutdown/detachment policy, close dependencies in reverse order, then release the cross-process lock.

The host MUST NOT expose a production RuntimePort by wiring only the current in-memory Supervisor. All mandatory dependencies and platform controls must be validated before readiness.

## 4. Durable attachment record

The host-owned record contains only the minimum evidence required to locate and reauthenticate one worker:

- schema version;
- exact RuntimeIdentity;
- attachment state and monotonically increasing generation;
- platform identifier and host boot/session identifier where available;
- PID plus kernel-derived process-generation identity and effective OS identity;
- expected executable file identity/digest;
- stable private workspace and IPC endpoint locators;
- launch operation ID and bounded creation/update timestamps.

The record MUST NOT contain reusable tokens, IPC challenges, Registry tokens, credentials, signing keys, authorization grants, raw environment variables, or command-line secrets.

The repository MUST enforce atomic updates, uniqueness of active RuntimeIdentity/process locators, generation checks, and fail-closed schema evolution.

## 5. Startup and shutdown ordering

Startup order:

1. Validate host configuration and platform capability profile.
2. Initialize storage and repositories and apply supported migrations.
3. Acquire and retain the existing cross-process Plugin recovery lock.
4. Recover installation operations.
5. Recover lifecycle operations.
6. Reconcile host attachment records and worker process identities.
7. Perform fresh authenticated IPC reattachment where supported.
8. Keep reattached workers dormant pending current Core authorization for any new Plugin work.
9. Expose discovery/readiness only after every required reconciliation result is terminal and safe.

Shutdown order:

1. Stop accepting new Plugin operations.
2. Drain in-flight lifecycle and host operations.
3. Stop or detach workers according to the accepted platform policy, preserving attachment records until exit is confirmed.
4. Close IPC endpoints, supervisors, repositories, and other host-owned dependencies in reverse construction order.
5. Release the cross-process lock last.

Startup reconciliation MUST NOT implicitly activate or restart workers.

## 6. Production readiness gates

Production Plugin execution remains disabled until all of the following are implemented and verified:

- Host attachment repository and schema migrations.
- Crash-safe two-phase launch with an enforceable dormant bootstrap state.
- Linux, macOS, and Windows process-generation identity adapters.
- Stable private IPC endpoint recreation and bounded worker reconnect behavior.
- Fresh challenge-response reattachment over the existing bounded protocol.
- Current Core authorization before any post-restart Plugin work.
- Platform-specific crash semantics, including Windows Job Object KILL_ON_JOB_CLOSE.
- Atomic cleanup and retention of ambiguous attachment records.
- Cross-process startup lock integration and reverse-order failure cleanup.
- CPU, memory, process, wall-clock, filesystem, network, IPC, stdout/stderr, and temporary-storage enforcement under an accepted platform policy.
- End-to-end crash tests at every launch and stop boundary, proving that no untracked worker can execute Plugin work.
- CI coverage on every declared supported operating system, including authenticated Windows named-pipe peer-PID validation and its connection-lifetime race regression.
- Explicit reconciliation of the dormant bootstrap design with PLR-ADR-0006 executable-entrypoint rules.

Passing this ADR or implementing attachment persistence alone does not enable production execution.

## 7. Explicitly out of scope

- Capability invocation, streaming, bidirectional events, and Agentic Plugin orchestration.
- SDK lifecycle RPCs.
- Marketplace Registry, trust-root, or credential provisioning.
- Automatic restart policy.
- Plugin update/rollback orchestration.
- Final numeric OS resource defaults and complete sandbox mechanisms where not already covered by a separate accepted host policy.

## 8. Implementation sequence

Implementation proceeds in independently reviewable increments:

1. Host attachment repository contract, schema, migrations, and process-generation identity abstractions.
2. Platform process identity implementations and conformance tests.
3. Stable IPC endpoint lifecycle and dormant worker reconnect protocol.
4. Fresh reattachment handshake and supervisor reattachment.
5. Crash-safe launch registration and stop/cleanup ordering.
6. Production host composition and startup/shutdown coordinator integration.
7. Cross-platform crash, spoofing, PID-reuse, race, and resource-exhaustion tests.

No increment may weaken fail-closed startup behavior or independently enable production Plugin execution.
