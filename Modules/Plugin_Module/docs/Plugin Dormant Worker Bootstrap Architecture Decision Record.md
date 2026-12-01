# Plugin Dormant Worker Bootstrap Architecture Decision Record

**ADR:** PLR-ADR-0008  
**Status:** Accepted  
**Accepted:** 2026-11-30  
**Supersedes:** Plugin Dormant Worker Bootstrap Architecture Decision Review (PLR-DR-003, W39–W48)  
**Related:** PLR-ADR-0003, PLR-ADR-0005, PLR-ADR-0006, PLR-ADR-0007

## 1. Context

PLR-ADR-0007 requires a runtime to remain dormant until the host has completed fresh IPC authentication and obtained current Core authorization. The direct launch of the developer-owned `Manifest.EntryPoint` cannot enforce that ordering: Plugin code can execute before the handshake and authorization complete. A direct Plugin process also cannot be trusted to stop its own work or descendants after host disconnection.

PLR-DR-003 proposed a trusted host-distributed bootstrap process, a separately verified Plugin payload child, explicit activation, dormant reconnect, and platform-specific process containment. The project owner accepted W39–W48 as one coherent decision set on 2026-11-30.

This ADR makes those decisions normative. It defines architecture and implementation constraints; it does not claim the bootstrap, sandbox, or production runtime is implemented or enabled.

## 2. Accepted decisions

All decisions W39–W48 are accepted. The following requirements are normative.

### D1 / W39 — Trusted bootstrap owns initial launch

The host MUST launch a host-distributed, independently verified PRIDE Bootstrap executable. It MUST NOT launch the Plugin's `Manifest.EntryPoint` as the initial runtime process.

The bootstrap's version and digest are controlled by the PRIDE host installation/update process. It is not selected by Plugin manifest metadata and is not part of the Plugin package.

### D2 / W40 — Manifest entry point remains a verified payload

`Manifest.EntryPoint` remains the developer-owned native Plugin payload. The host MUST resolve it from the exact immutable verified Plugin version, validate its package-relative path and native executable format, and bind its exact digest before activation.

The trusted bootstrap starts this payload only as a child process after receiving an explicit activation command. Existing PLR-ADR-0006 rules for confined paths, native executable validation, no shell, fixed arguments, and minimal environment continue to apply to the payload. Direct-entrypoint launch MUST NOT remain as a compatibility fallback.

### D3 / W41 — Core-authorized explicit activation

The bootstrap MUST complete OS peer authentication and a fresh identity-bound host handshake and report Dormant before any Plugin payload process is created.

The host MUST obtain current authorization from Core for the requested activation. Core remains the sole authorization authority. Only after authorization succeeds may the host send an explicit activation command bound to the exact RuntimeIdentity and operation ID over the authenticated bootstrap control channel.

The bootstrap validates the command and immutable launch binding; it does not interpret permission metadata or make authorization decisions. No reusable grant, credential, token, or authorization evidence is sent to the bootstrap. Failed, stale, mismatched, or ambiguous authorization MUST NOT create a payload process.

### D4 / W42 — Bootstrap owns disconnect and dormant lifecycle

The bootstrap owns host-facing IPC, bounded reconnect, dormant/active state, payload supervision, and bounded output forwarding.

On host IPC loss, the bootstrap MUST stop the payload and confirm its exit before reporting Dormant. It MUST use bounded disconnect detection and reconnect deadlines. Reconnection always requires fresh OS peer authentication and a fresh challenge-response. Reconnection MUST NOT reactivate the payload; a new activation requires a new current Core authorization decision.

If the bootstrap cannot prove the payload and descendants have stopped, it MUST report an ambiguous/Unknown outcome and MUST NOT claim Dormant. If the bounded reconnect grace period expires, the bootstrap exits.

### D5 / W43 — No host authority inherited by payload

The Plugin payload MUST NOT receive the host IPC endpoint, host credentials, Registry tokens, signing keys, database handles, host-only configuration handles, or inherited host environment.

The payload receives only an explicitly defined minimal argument/environment set and the resources allowed by the host-enforced execution policy. The payload cannot connect directly to the host control channel. Capability invocation, streaming, and Agentic Plugin orchestration are outside this ADR.

### D6 / W44 — Immutable host-owned bootstrap configuration

The host MUST create a private, immutable configuration record binding at minimum:
- exact RuntimeIdentity;
- bootstrap control protocol version;
- exact verified payload relative path or host-created immutable runtime-copy locator;
- payload SHA-256 digest;
- fixed execution policy reference;
- attachment generation and launch operation binding needed to reject stale configuration.

The record MUST contain no secrets, credentials, tokens, reusable challenges, or authorization grants. The bootstrap validates schema, identity, generation, path confinement, executable file identity, and digest before activation.

The payload path MUST resolve beneath the exact verified installed-version root or a host-created immutable runtime copy. Traversal, symlinks, special files, mutable replacement, and digest mismatch fail closed.

The configuration MUST NOT be exposed in the payload working directory or through inherited handles. The bootstrap consumes it before activation and removes it from payload-visible storage; where that cannot be enforced, implementation MUST use a restricted identity or protected handle. Same-user file mode bits alone are not an adequate isolation boundary. Serialization format, ACL/ownership, and handle-transfer details MUST be specified and tested before implementation is enabled.

### D7 / W45 — Versioned bootstrap control protocol

Bootstrap control requires an explicitly versioned protocol increment. The implementation MUST NOT reinterpret v1 messages or silently accept unknown message types.

The protocol MUST define bounded, request-ID-bound messages for at least:
- bootstrap status (Dormant, Active, Stopping, Unknown);
- activate, bound to RuntimeIdentity and operation ID;
- activation acknowledgement with typed outcome;
- deactivate and deactivation acknowledgement;
- bounded liveness/heartbeat sufficient to detect host disconnection.

It MUST retain strict frame-size, UTF-8, JSON shape, identity, request correlation, deadline, and unknown-field/message validation rules consistent with the runtime IPC security contract. Exact message schemas and version negotiation are implementation contract work.

### D8 / W46 — Platform-specific process-tree containment is mandatory

Containment MUST prove all of the following:
1. The host can terminate the bootstrap and every Plugin descendant for one RuntimeIdentity.
2. The bootstrap can terminate the complete Plugin payload process tree without terminating itself.
3. A payload cannot escape its assigned boundary or survive bootstrap crash.
4. The payload cannot inherit host IPC or bootstrap-only configuration handles.
5. Host/OS controls enforce resource, filesystem, network, process-count, and wall-clock limits; Plugin cooperation is insufficient.

**Linux and macOS:** a process group alone is not sufficient proof against a hostile native payload escaping or surviving its supervisor. The implementation MUST select and adversarially test platform controls that provide complete child-tree termination and prevent boundary escape. If those controls cannot be established for a platform and supported deployment profile, Plugin runtime activation MUST remain unsupported on that platform.

**Windows:** bootstrap and payload MUST remain within host-owned Job Object containment. The child boundary must allow bootstrap to terminate the payload tree independently while the host can terminate the entire runtime tree. Nested Job Object behavior, inheritance, breakaway restrictions, and crash cleanup MUST be verified on each supported Windows baseline.

No platform may fall back silently to PID-only cleanup, process-group-only claims, or weaker containment. Unsupported platform profiles MUST fail closed before payload activation.

### D9 / W47 — Separate durable bootstrap and payload evidence

The host-owned attachment repository MUST persist bootstrap and payload identities separately, including:
- exact RuntimeIdentity and attachment generation;
- trusted bootstrap version, digest, and process-generation identity;
- Plugin payload artifact identity and digest;
- payload process-generation identity while active;
- bootstrap state (Dormant, Active, Stopping, Unknown);
- operation ID and bounded workspace/endpoint locators and timestamps.

PIDs remain lookup hints, never durable identity. Records MUST NOT contain reusable challenges, credentials, authorization grants, or raw environment values. Reattachment requires generation-safe process identity verification and a fresh authenticated handshake. Host restart/reconciliation MUST NOT infer Dormant or Stopped from missing in-memory state or a persisted PID alone.

### D10 / W48 — Production execution remains disabled until gates pass

Production Plugin execution MUST remain disabled until all required bootstrap, host composition, Core authorization, platform containment, crash/disconnect, reattachment, resource-control, and adversarial end-to-end tests pass for each explicitly supported OS/profile.

Passing unit tests or protocol conformance alone is insufficient. A platform that cannot satisfy W46 remains unsupported. No implementation convenience or compatibility fallback may weaken these requirements.

## 3. Required launch and activation sequence

1. Resolve the exact immutable verified Plugin artifact and RuntimeIdentity.
2. Verify and prepare the host-distributed bootstrap and Plugin payload separately, recording independent digests.
3. Create the private runtime workspace, host-owned attachment intent, stable IPC endpoint, and immutable bootstrap configuration.
4. Launch the trusted bootstrap under the host-owned outer process boundary using fixed non-secret bootstrap configuration only.
5. Authenticate the OS peer and complete a fresh identity-bound handshake.
6. Require an explicit Dormant status and verify that no payload process exists.
7. Obtain current Core authorization for the exact requested activation.
8. Send an authenticated, versioned activation command bound to RuntimeIdentity and operation ID.
9. Bootstrap revalidates immutable configuration and payload identity, then starts the exact payload under the platform-specific child containment boundary.
10. Verify payload process-generation identity and resulting state; process creation alone is not Running.
11. Persist bootstrap and payload attachment evidence transactionally.
12. On disconnect/deactivation, terminate and confirm the payload tree before reporting Dormant or releasing attachment resources.

Any mismatch, failed authorization, unsupported platform capability, uncertain process termination, or partial persistence failure MUST fail closed and preserve enough attachment evidence for recovery.

## 4. Ownership boundaries

- **Core:** sole authorization authority and platform-level policy decision maker.
- **Plugin Module:** Plugin lifecycle invariants, immutable RuntimeIdentity, operation sequencing, and SDK-neutral RuntimePort orchestration.
- **Trusted host:** bootstrap distribution/verification, immutable launch configuration, process creation, attachment persistence, IPC endpoint, OS identity, process containment, resource controls, and cleanup.
- **Bootstrap:** authenticated host control channel, dormant/active state machine, payload launch under the fixed host policy, payload termination, reconnect, and bounded output forwarding.
- **Plugin payload:** untrusted developer code with only explicitly brokered and authorized capabilities.

The bootstrap is a trusted runtime mechanism, not an authorization authority or a replacement for host sandbox enforcement.

## 5. Required implementation sequence

1. Define and test the immutable bootstrap configuration schema and payload binding.
2. Define platform-specific outer/child containment contracts, adversarial test plans, and an explicit supported OS/profile matrix.
3. Define bootstrap protocol v2 message schemas, state transitions, and conformance tests.
4. Implement the trusted bootstrap executable and dormant state machine without enabling production activation.
5. Refactor host preparation and RuntimePort so bootstrap and payload have separate paths, digests, process identities, and containment ownership.
6. Integrate separate bootstrap/payload attachment persistence and fresh reattachment.
7. Implement bounded disconnect, child-tree termination, crash cleanup, and output forwarding.
8. Complete cross-platform authorization, process escape, crash, disconnect, reattachment, resource-limit, and adversarial end-to-end tests.
9. Enable production activation only through an explicit release gate after every required test and platform capability is verified.

Implementation must not skip ahead by enabling payload execution before the containment contract is proven. In particular, platform support is a result of verified controls, not an assumption based on operating-system name.

## 6. Consequences

- The existing direct Plugin entrypoint launcher must be refactored; it cannot remain the production launch path.
- Runtime attachment evidence must distinguish trusted bootstrap from untrusted payload.
- Runtime IPC gains a new versioned bootstrap control contract; v1 remains unchanged for its existing consumers.
- Linux/macOS support may be narrower or unavailable until a robust containment mechanism is implemented and tested.
- Windows nested Job Object semantics become a mandatory implementation and compatibility test surface.
- Production execution remains disabled throughout the staged implementation until all security gates pass.
