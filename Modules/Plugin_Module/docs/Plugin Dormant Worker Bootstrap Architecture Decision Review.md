# Plugin Dormant Worker Bootstrap Architecture Decision Review

**Document ID:** PLR-DR-003  
**Status:** Accepted — superseded by PLR-ADR-0008  
**Date:** 2026-11-30  
**Related:** PLR-ADR-0003, PLR-ADR-0005, PLR-ADR-0006, PLR-ADR-0007, PLR-ADR-0008

## 1. Purpose

PLR-ADR-0007 requires a worker to remain dormant until the host has completed fresh IPC authentication and obtained current Core authorization. It also requires a worker to return to a bounded dormant state when the host disconnects.

The current implementation launches the developer-owned `Manifest.EntryPoint` directly as the supervised process and then performs the host handshake. This ordering cannot enforce dormancy before Plugin code begins executing. A native Plugin process also cannot be assumed to stop doing local work merely because its host IPC connection is lost.

This review proposes a trusted bootstrap process that owns the host control channel and supervises the developer-owned Plugin executable as a separate child process.

This is a design proposal. It does not enable Plugin execution or change the accepted production-readiness gates.

## 2. Current gap

Current flow:

1. Host prepares `Manifest.EntryPoint` as the executable.
2. Host launches that executable.
3. Host accepts its IPC connection and performs the identity-bound handshake.
4. RuntimePort reports Running after handshake.

The process can execute Plugin code between steps 2 and 3. That violates the two-phase launch invariant in PLR-ADR-0007.

A direct executable also has no trusted component that can guarantee it stops Plugin work, terminates its child process tree, and reconnects in a dormant state after host disconnection.

## 3. Proposed architecture

### 3.1 Process roles

**Trusted PRIDE Bootstrap**
- A host-distributed executable, installed and verified independently of the Plugin package.
- Its version and digest are controlled by the PRIDE host installation/update process.
- It is the process launched and authenticated by the host.
- It owns the host-facing IPC connection, reconnect loop, dormant/active state machine, Plugin child supervision, and bounded output forwarding.
- It is not selected through Plugin Manifest metadata.

**Plugin payload**
- The developer-owned native executable declared by `Manifest.EntryPoint` in the exact verified immutable Plugin version.
- It is launched only by the trusted bootstrap after an explicit host activation command.
- It is always a child process; it is never the host's initial executable.
- It receives no host IPC endpoint, Core credentials, Registry tokens, signing keys, database handles, or inherited host environment.
- Its arguments and environment are host/bootstrap-defined and minimal; Manifest-defined command-line arguments remain unsupported.

### 3.2 Launch and activation flow

1. Resolve the exact immutable Plugin artifact and verify its identity/digest.
2. Prepare the host-owned bootstrap executable and the Plugin payload as separate files with separate digests.
3. Create the private runtime workspace, stable IPC endpoint, and host-owned attachment intent.
4. Launch the trusted bootstrap with only the fixed bootstrap contract and non-secret endpoint/protocol configuration.
5. Bootstrap connects to the host and completes OS peer authentication plus a fresh identity-bound challenge-response.
6. Bootstrap reports **Dormant**. No Plugin payload process exists at this point.
7. Host obtains current authorization from Core for the requested activation.
8. Only after authorization succeeds, host sends an explicit activation command bound to the operation ID and exact RuntimeIdentity.
9. Bootstrap validates the activation request against its immutable launch configuration and starts the exact prepared Plugin payload.
10. Bootstrap reports the resulting runtime observation. Process creation alone is not Running; the host must verify the expected child process state.

Core remains the sole authorization authority. The bootstrap does not evaluate permission IDs or make authorization decisions. The host sends no reusable authorization grant or credential to the bootstrap; it sends only the result-bearing activation command over the already authenticated host channel.

### 3.3 Host disconnection and reattachment

- Loss of the host IPC connection immediately moves the bootstrap into a disconnect-handling state.
- The bootstrap must stop the Plugin payload and confirm its exit before it enters Dormant.
- While Dormant, the bootstrap may perform only bounded reconnect work against the fixed host-created endpoint.
- Reconnection always performs fresh OS peer authentication and a fresh challenge-response. A previous handshake is never reused.
- A reconnect grace period is host policy. If it expires, the bootstrap exits.
- The bootstrap must not restart the payload merely because IPC reconnects. A new activation requires current Core authorization.
- If the bootstrap cannot prove the payload has stopped, it reports an ambiguous outcome and must not claim Dormant.

The implementation must define a bounded disconnect-detection deadline and test it under host crash, connection close, half-open connection, and transport failure conditions.

## 4. Bootstrap configuration and payload binding

The bootstrap must not accept arbitrary command strings, caller arguments, environment maps, or paths from an untrusted IPC message.

The proposed contract is:

- The host creates a private, immutable, host-owned bootstrap configuration record in the runtime workspace.
- The record binds the exact RuntimeIdentity, bootstrap protocol version, Plugin payload relative path, Plugin payload SHA-256, and fixed execution policy reference.
- The record contains no credentials, tokens, secrets, or authorization grants.
- The bootstrap validates the record's schema, identity, path confinement, payload file identity, and digest before activation.
- The payload path must resolve beneath the exact verified installed-version root or a host-created immutable runtime copy. Symlinks, traversal, special files, and digest mismatch fail closed.
- The bootstrap configuration is not exposed in the Plugin payload's working directory or inherited handles. The bootstrap consumes it before activation and removes it from payload-visible storage; if the platform cannot enforce that boundary, use a restricted identity or protected handle rather than relying on same-user file mode bits.
- The bootstrap does not interpret Manifest fields as arbitrary arguments or environment instructions.

The final serialization format and filesystem ownership/ACL details must be specified in the implementation contract before code is enabled.

## 5. Process and isolation boundary

The bootstrap and Plugin payload are separate OS processes. The host owns the outer runtime process boundary; the bootstrap owns the active payload child boundary.

The platform adapters must prove all of the following:

1. The host can terminate the bootstrap and every Plugin descendant for one RuntimeIdentity.
2. The bootstrap can terminate the complete Plugin payload process tree without terminating itself.
3. A Plugin payload cannot escape its assigned process boundary or survive a bootstrap crash.
4. The Plugin payload cannot inherit the bootstrap's host IPC endpoint or host-only configuration handles.
5. Resource, filesystem, network, process-count, and wall-clock limits are enforced by the host/OS, not by Plugin cooperation.

Platform implications:

- **Linux/macOS:** a process group alone is not sufficient proof that a hostile native payload cannot escape or survive its supervisor. The implementation must select and test platform controls that provide complete child-tree termination and prevent boundary escape. If those controls cannot be established on a platform, runtime activation remains unsupported there.
- **Windows:** the bootstrap and payload must remain inside host-owned Job Object containment. The child boundary must permit the bootstrap to terminate the payload tree independently while the host can still terminate the complete runtime. Nested Job Object behavior, inheritance, breakaway restrictions, and crash cleanup require explicit tests on supported Windows versions.

No platform may silently fall back to PID-only cleanup or a weaker process boundary.

## 6. IPC protocol implications

The current runtime IPC v1 message set has `hello`, `ready`, health, shutdown, and error messages. It has no explicit dormant activation/deactivation control.

The bootstrap requires explicit, bounded, request-ID-bound control messages, at minimum:

- `bootstrap_status` with Dormant / Active / Stopping / Unknown state;
- `activate` bound to the exact RuntimeIdentity and operation ID;
- `activation_ack` with a typed result;
- `deactivate` and `deactivation_ack`;
- a bounded liveness/heartbeat mechanism sufficient to detect host disconnection.

Protocol evolution must be explicit and versioned. Do not silently reinterpret existing v1 messages or accept unknown message types. The implementation proposal should use a new protocol version for the bootstrap control contract and retain strict frame, UTF-8, JSON, request-ID, and message-shape validation.

The Plugin payload does not connect directly to the host IPC endpoint. Capability invocation, streaming, and Agentic Plugin orchestration remain out of scope.

## 7. Attachment persistence and identity

The host attachment record must distinguish:

- trusted bootstrap executable identity/digest and process-generation identity;
- Plugin payload artifact identity/digest;
- exact RuntimeIdentity;
- bootstrap observation (Dormant, Active, Stopping, Unknown);
- payload process-generation identity while active;
- attachment generation, operation ID, workspace locator, endpoint locator, and bounded timestamps.

PIDs remain lookup hints, not durable identity. The record must not store reusable IPC challenges, credentials, authorization grants, or raw environment values.

On Linux/macOS, reattachment may restore the bootstrap control channel only after verifying the bootstrap process generation, effective OS identity, executable identity, and fresh handshake. The payload must be confirmed stopped before the bootstrap is considered safely Dormant.

On Windows, host death is expected to close the outer Job Object and terminate the runtime. Startup must prove the exact prior bootstrap/payload process tree is gone before clearing the attachment.

## 8. Reconciliation with PLR-ADR-0006

The proposal clarifies executable ownership without changing the Plugin Manifest contract:

- The host launches the trusted PRIDE Bootstrap executable.
- `Manifest.EntryPoint` remains the developer-owned native Plugin payload.
- Existing native executable validation, immutable artifact binding, no-shell execution, and no Manifest-defined arguments remain applicable to the payload.
- The bootstrap is a host-owned runtime component and is not a Plugin package entry point.
- The current `PrepareWorkerExecutable` / `LaunchRequest` flow must be split so bootstrap and payload have separate paths, digests, and validation.
- The current post-launch handshake must become a bootstrap handshake that establishes Dormant, not Plugin readiness.

This clarification is required before production composition. Existing direct-entrypoint launch behavior must not remain as a compatibility fallback.

## 9. Proposed decision set

| ID | Proposed decision |
|---|---|
| W39 | Launch a host-distributed trusted PRIDE Bootstrap, never the Plugin Manifest entry point directly. |
| W40 | Keep `Manifest.EntryPoint` as a separately verified native payload child. |
| W41 | Require explicit Core-authorized activation over the authenticated bootstrap control channel. |
| W42 | Bootstrap owns disconnect handling, payload termination, dormant reconnect, and bounded exit. |
| W43 | Plugin payload receives no host IPC endpoint, host credentials, or inherited environment. |
| W44 | Use a host-created immutable bootstrap configuration bound to exact RuntimeIdentity and payload digest. |
| W45 | Introduce a versioned bootstrap control protocol with explicit activation/deactivation and status messages. |
| W46 | Require platform-specific containment that lets bootstrap stop the payload tree while host can terminate the entire runtime tree. |
| W47 | Persist bootstrap and payload identities separately in host-owned attachment evidence. |
| W48 | Keep production Plugin execution disabled until all platform containment and crash-boundary tests pass. |

## 10. Required tests and release gates

Before runtime activation can be enabled, tests must prove:

- No Plugin payload code executes before the bootstrap handshake and current Core authorization.
- Failed authorization never creates a payload process.
- Wrong RuntimeIdentity, operation ID, payload digest, bootstrap version, or configuration is rejected.
- A Plugin payload cannot read the host IPC endpoint or bootstrap-only configuration.
- Host disconnect stops the payload within the configured bound and leaves the bootstrap dormant.
- Reconnect requires fresh peer authentication and challenge-response and does not auto-activate the payload.
- Bootstrap crash, host crash, child crash, forced termination, and ambiguous reaping cannot leave an untracked payload process executing.
- Descendant processes cannot escape the host-owned runtime boundary.
- Windows Job Object containment and Linux/macOS process-tree containment are verified independently.
- stdout/stderr remain bounded and drained while the bootstrap supervises the payload.
- Startup reconciliation, attachment generation, cleanup ordering, and reverse-order shutdown remain fail-closed.

Passing these tests is necessary but not sufficient: the complete host resource-control and sandbox policy, Core authorization wiring, and adversarial end-to-end verification remain mandatory.

## 11. Implementation sequence after decision acceptance

1. Accept the bootstrap ownership, payload, activation, and protocol decisions.
2. Define the bootstrap configuration schema and exact immutable payload binding.
3. Define platform-specific bootstrap/payload containment contracts and supported OS matrix.
4. Add bootstrap control protocol types and conformance tests.
5. Implement the trusted bootstrap executable and dormant state machine.
6. Refactor host preparation and RuntimePort launch to start bootstrap separately from payload.
7. Integrate attachment persistence and reattachment with bootstrap/payload identities.
8. Add cross-platform crash, disconnect, authorization, process-tree, and escape tests.
9. Keep production activation disabled until all PLR-ADR-0007 gates are met.

## 12. Decision outcome

The project owner accepted W39–W48 as one coherent architecture decision set on 2026-11-30. The accepted normative requirements are recorded in **PLR-ADR-0008 — Plugin Dormant Worker Bootstrap Architecture Decision Record**.

W46 remains a hard security gate: if a supported OS cannot prove child-tree containment and cleanup, that OS remains unsupported for Plugin execution rather than silently weakening the boundary.
