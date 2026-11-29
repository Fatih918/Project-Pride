# Plugin Runtime Host Composition and Startup Reattachment Decision Review

**Status:** Accepted — superseded by PLR-ADR-0007  
**Scope:** Durable host-owned worker identity, authenticated reattachment after host restart, runtime attachment persistence, and production composition boundaries.  
**Depends on:** PLR-ADR-0005, PLR-ADR-0006, PLR-ADR-0003, the RuntimePort contract, and the Production Host Integration Contract.

## 1. Purpose

PR #130 integrates the in-memory process supervisor with the lifecycle RuntimePort. It does not provide production host composition or startup reattachment.

The current behavior is intentionally fail-closed but creates a hard operational gap: lifecycle persistence retains a RuntimeIdentity, while the process supervisor and authenticated IPC connection exist only in memory. After a host restart, RuntimePortAdapter.Observe returns UNKNOWN for every persisted identity because the new supervisor has no process record. Startup reconciliation therefore blocks readiness even if a worker process is still alive.

This review defines the durable attachment contract required to resolve that gap without trusting a PID, process name, executable path, endpoint path, or worker self-assertion as sufficient identity.

The review does not enable capability invocation, define a complete OS sandbox, or provide production credentials/trust configuration.

## 2. Current implementation gap

The current lifecycle RuntimeIdentity is deliberately SDK-neutral and contains:
- host-generated runtime instance ID;
- Plugin ID;
- immutable Plugin version;
- verified artifact SHA-256 digest.

It intentionally excludes PIDs, process handles, socket paths, and OS-specific data.

The current RuntimePortAdapter:
- observes only processes already present in its in-memory Supervisor;
- returns UNKNOWN when a persisted identity is absent from that map;
- starts workers through a host-supplied preparation port and host-created IPC listener;
- retains the authenticated IPC connection only in memory.

The current startup reconciler correctly treats UNKNOWN as fatal. It must not be weakened to infer STOPPED from an absent process record.

## 3. Non-negotiable invariants

1. The lifecycle RuntimeIdentity remains platform-neutral. OS attachment metadata belongs to the trusted host adapter and its persistence layer.
2. Persisted Running is never proof of a live process.
3. A PID, process name, executable path, working directory, IPC endpoint, or worker-reported identity is never sufficient by itself.
4. Reattachment must prove the exact process generation, OS peer identity, immutable Plugin identity, artifact digest, and a fresh challenge-response handshake.
5. Reattachment is observation/recovery only. It never starts, stops, restarts, or authorizes a Plugin.
6. A stale, missing, corrupt, duplicated, or ambiguous attachment record produces UNKNOWN and blocks readiness.
7. The host must never attach to a different process because a PID was reused.
8. The host must not clear a durable runtime identity until the exact worker is confirmed stopped.
9. Host-owned attachment records contain no reusable bearer secret, IPC challenge, Registry token, signing key, or Plugin credential.
10. Startup reconciliation remains bounded and fail-closed on every supported platform.
11. The cross-process Plugin recovery lock remains held for the complete Plugin subsystem lifetime.
12. A worker must not execute Plugin code before the host has durably recorded the launch attachment and completed the authenticated handshake.

## 4. Decisions for review

### W28 — Ownership and location of OS attachment metadata

**Recommendation: A.** Keep OS-specific attachment metadata in a host-owned persistence adapter/table, separate from the Plugin Module's domain RuntimeIdentity and lifecycle schema.

- A. Host-owned attachment repository keyed by the exact RuntimeIdentity.
- B. Add PID, endpoint, and platform fields to the Plugin Module RuntimeIdentity.
- C. Store attachment metadata only in files beside the worker.

Option A preserves the SDK-neutral Module boundary and gives the host control over OS-specific schema and retention. Option B leaks platform details into the Module. Option C makes atomic updates, cross-process coordination, and consistency with lifecycle operations harder.

### W29 — Durable process-generation identity

**Recommendation: A.** Persist a platform-specific process locator containing the OS PID plus a kernel-derived process creation identity (for example, process start time/sequence or creation timestamp), effective OS user identity, and the expected executable file identity. Validate all fields against the live OS process before accepting reattachment.

- A. PID plus kernel-derived process-generation identity and independently checked executable identity.
- B. PID plus executable path.
- C. PID only.

The PID is only a lookup hint. A reused PID must never match the old runtime. If a platform cannot reliably obtain and validate a process-generation identity, that platform must not claim reattachment support.

### W30 — Reattachment IPC topology

**Recommendation: A.** Retain host-created local IPC. Use a stable, per-instance endpoint locator inside the private host-owned runtime workspace; after restart the host safely recreates the listener and the existing worker reconnects to it. The worker retries only the fixed local endpoint with bounded backoff. The host reauthenticates every connection with OS peer credentials and a fresh challenge.

- A. Worker reconnects to a host-owned, stable local IPC endpoint; host recreates listener.
- B. Worker exposes a local listener and host reconnects to it.
- C. Use loopback TCP with a persisted bearer token.

The endpoint is a locator, not a credential. Private directory ownership/permissions, process-generation checks, OS peer credentials, and a fresh challenge remain mandatory. No network listener or reusable token is introduced.

### W31 — Reattachment handshake

**Recommendation: A.** Reuse the versioned bounded IPC framing, but require a fresh host challenge and exact identity binding on every initial connection and reattachment. A reattached worker must prove Plugin ID, immutable version, instance ID, artifact digest, protocol version, and the OS peer identity. The host must not reuse the previous challenge or authorization decision.

- A. Fresh challenge-response on every connection, with exact immutable identity.
- B. Reuse the original startup challenge after host restart.
- C. Trust a successful OS PID lookup without IPC.

Option A prevents replay of stale handshake evidence and confirms that the worker still controls the expected channel.

### W32 — Worker behavior while the host is unavailable

**Recommendation: A.** A worker must not execute new Plugin work while disconnected from its host. It may remain alive in a bounded dormant/bootstrap state and reconnect to the stable endpoint. If it cannot reattach within a host-configured bounded grace period, it exits; the host later confirms STOPPED or blocks readiness if exit cannot be proven.

- A. Dormant while disconnected; bounded reconnect; self-exit after grace expiry.
- B. Continue executing independently while disconnected.
- C. Exit immediately whenever the IPC connection drops.

Option A permits controlled reattachment without allowing unmediated execution. The worker must not retain or exercise host capabilities while disconnected. The exact grace period is deployment policy, not a Plugin-controlled setting.

### W33 — Launch crash window and durable registration

**Recommendation: A.** Use a two-phase host launch protocol. First persist a host-owned launch intent and endpoint/workspace identity. Then launch a bootstrap worker that cannot load or execute Plugin code. Persist the exact OS process-generation locator, authenticate the worker, and only then release it into the runtime-ready state. Any crash before the final release leaves a dormant worker that cannot execute Plugin code and can be safely reconciled.

- A. Durable launch intent → dormant bootstrap → durable process locator → fresh authenticated handshake → explicit host release/readiness.
- B. Spawn the executable and persist its PID afterward.
- C. Persist the PID only after the worker reports Ready.

Options B and C leave a crash window in which an untracked worker may be executing. The bootstrap must fail closed and must not treat its own readiness message as authorization to execute Plugin code.

### W34 — Platform crash semantics

**Recommendation: A.** Define explicit per-platform behavior instead of pretending that all operating systems provide identical process reattachment semantics.

- A. Linux/macOS may reattach only when process-generation identity and reconnecting IPC are verified. Windows workers remain inside the host-owned Job Object with KILL_ON_JOB_CLOSE; after host death they are expected to terminate and startup must confirm the exact process generation is gone before clearing the identity.
- B. Require identical reattachment behavior on all platforms, even where the OS process boundary cannot safely be recovered.
- C. Disable runtime support on every platform after a host restart.

Option A preserves the existing Windows Job Object crash-containment invariant while permitting reattachment only where the host can prove it. Any platform lacking the required primitives reports UNKNOWN and remains unavailable.

### W35 — Attachment record lifecycle

**Recommendation: A.** Store attachment records with explicit states (Preparing, Spawned, Authenticated, Releasing, Released, Unknown), immutable RuntimeIdentity binding, endpoint locator, process-generation locator, and bounded timestamps. Update records transactionally and retain ambiguous records for diagnosis/recovery.

- A. Durable state machine in the host attachment repository.
- B. One unversioned JSON blob overwritten during launch and shutdown.
- C. Infer attachment state from the lifecycle observation alone.

The attachment state is host execution evidence, not a replacement for Module lifecycle intent/observation.

### W36 — Startup reconciliation behavior

**Recommendation: A.** Reconcile every persisted runtime identity against the host attachment record, exact OS process generation, executable identity, OS peer identity, and fresh IPC handshake. Only authenticated Running or confirmed Stopped is terminal for startup. Unknown, Starting, Stopping, Failed, identity mismatch, missing metadata, or timeout blocks readiness.

- A. Exact process + fresh authenticated IPC reattachment; confirmed process absence may establish Stopped only after generation-safe lookup.
- B. Treat missing host attachment metadata as Stopped.
- C. Relaunch workers whose attachment cannot be found.

The reconciler must not mutate administrative desired state, perform automatic restart, or invoke Core authorization using stale evidence.

### W37 — Stop/Terminate and attachment cleanup ordering

**Recommendation: A.** Keep the attachment record until process exit is confirmed. After confirmed exit, close IPC, reap/forget the process, release the private workspace and endpoint, then mark the attachment Released. If cleanup or process state is ambiguous, retain the record and return a safe typed failure.

- A. Confirm exit → release resources → mark Released; retain evidence on uncertainty.
- B. Delete the attachment record before requesting termination.
- C. Remove the workspace whenever the graceful shutdown request is acknowledged.

A shutdown acknowledgement alone is not proof that the process exited.

### W38 — Authorization during reattachment

**Recommendation: A.** Reattachment is a narrowly scoped recovery/observation operation and does not reuse an old lifecycle authorization decision. It must not enable new Plugin work. Before the worker is released to execute after reconnection, the host must require current Core authorization through the established boundary or a separately specified host-controlled continuation policy.

- A. Reauthenticate runtime identity, keep worker dormant, and require current authorization before execution resumes.
- B. Treat the original Start authorization as a permanent grant for the lifetime of the process.
- C. Let the Plugin worker decide whether it can resume.

Option A preserves Core as the sole authorization authority. The precise authorization request and continuation semantics must be specified before production execution is enabled.

## 5. Proposed host composition boundary

The production host should compose the following responsibilities without moving them into the Plugin Module:

1. **Host configuration:** validated data root, supported OS profile, runtime resource policy, endpoint policy, and enabled/disabled feature gates.
2. **Verified artifact preparation:** resolve the exact immutable installed artifact and prepare the native bootstrap executable without accepting caller-controlled paths.
3. **Attachment repository:** persist host-owned launch/attachment state keyed by exact RuntimeIdentity.
4. **Process identity adapter:** capture and validate process-generation identity using OS facilities; never trust PID alone.
5. **IPC endpoint manager:** create/recreate private local endpoints, authenticate OS peers, enforce bounded framing, and perform fresh challenge-response.
6. **Worker supervisor:** own process handles, process group/Job Object, output drainers, shutdown, forced termination, and reaping.
7. **Isolation/resource adapter:** apply the separately accepted OS sandbox/resource profile before Plugin code is released.
8. **RuntimePortAdapter:** compose preparation, supervision, attachment, reattachment, and observation behind the existing SDK-neutral RuntimePort.
9. **Startup coordinator:** acquire the cross-process lock, recover installation and lifecycle journals, reconcile worker attachments, then expose discovery/readiness.
10. **Shutdown coordinator:** stop new operations, drain in-flight operations, stop or safely detach workers according to platform policy, close dependencies in reverse order, then release the lock.

The host must not construct a ready RuntimePort by wiring only the current in-memory Supervisor. Production readiness requires every mandatory host adapter to be present and validated.

## 6. Proposed durable attachment record

The host-owned record should contain only the minimum evidence needed to locate and reauthenticate one worker:

- schema version;
- exact RuntimeIdentity (instance ID, Plugin ID, immutable version, artifact digest);
- attachment state and monotonically increasing generation;
- platform identifier and host boot/session identifier where available;
- OS process locator (PID plus process-generation identity and effective OS identity);
- expected executable file identity/digest;
- stable private workspace and IPC endpoint locators;
- launch operation ID and bounded creation/update timestamps.

It must not contain:
- reusable authentication tokens or IPC challenges;
- raw environment variables or command-line secrets;
- Registry tokens, credentials, signing keys, or authorization grants;
- an assumption that a stored PID/endpoint proves the worker is alive.

The attachment repository must use atomic transactions and unique constraints preventing two active attachment records for the same RuntimeIdentity or process locator. It must reject schema downgrade, unknown mandatory fields, identity mismatch, and stale generation updates.

## 7. Production readiness gates

Production runtime execution remains disabled until all of the following are implemented and tested:

- Host attachment repository and schema migrations.
- Crash-safe two-phase launch protocol with a dormant bootstrap state.
- Linux, macOS, and Windows process-generation identity adapters.
- Stable private IPC endpoint recreation and worker reconnect behavior.
- Fresh challenge-response reattachment over the existing bounded protocol.
- Current Core authorization before any post-restart execution resumes.
- Platform-specific crash semantics, including Windows Job Object behavior.
- Atomic cleanup and retention of ambiguous attachment records.
- Cross-process startup lock integration and reverse-order failure cleanup.
- CPU, memory, process, wall-clock, filesystem, network, IPC, stdout/stderr, and temporary-storage enforcement according to an accepted platform policy.
- End-to-end crash tests that kill the host at every launch/stop boundary and prove no untracked worker can execute.
- CI coverage on every declared supported operating system.

Passing this review or merging the resulting ADR does not itself enable Plugin execution.

## 8. Explicitly out of scope

- Capability invocation, streaming, bidirectional events, and Agentic Plugin orchestration.
- SDK lifecycle RPCs.
- Marketplace Registry, trust-root, or credential provisioning.
- Automatic restart policy.
- Plugin update/rollback orchestration.
- A complete sandbox policy or numeric resource defaults; these require their own platform-specific review if not already accepted by the host deployment policy.

## 9. Decision outcome

**Decision outcome:** The project owner accepted option A for W28–W38 on 2026-11-29. The normative decisions are recorded in [PLR-ADR-0007](Plugin%20Runtime%20Host%20Composition%20and%20Startup%20Reattachment%20Architecture%20Decision%20Record.md). Implementation proceeds in separate increments: attachment persistence and process identity, worker reconnect/handshake, supervisor reattachment, startup/shutdown composition, and cross-platform crash conformance.
