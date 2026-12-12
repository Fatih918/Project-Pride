# Plugin Module Foundation Roadmap

> **Purpose:** Track the work required to complete the PRIDE Plugin Module foundation, from trusted installation through managed and isolated Plugin runtime execution.
>
> **Last reviewed:** 2026-12-12  
> **Scope:** Plugin Module, its Host Runtime boundary, Bootstrap Protocol, and the integration points required by the Plugin SDK and PRIDE Core.

This is an execution roadmap, not a claim that the Plugin Module is production-ready. Update the checkboxes and status whenever a milestone or acceptance gate changes. A design/ADR being complete does not mean its implementation is complete.

This review confirms the milestone boundaries and open acceptance gates below against the current repository tree and merged Plugin PR history through PR #233. No Plugin implementation milestone is promoted to complete by this documentation review.

## Status legend

- [x] **Done** — implemented or documented and merged, with the stated scope verified.
- [ ] **Todo** — not yet completed.
- **In progress** — actively being implemented or awaiting verification.
- **Blocked** — cannot proceed until a named dependency or decision is resolved.

## Current position

**Current milestone: M5 — OS-enforced runtime and payload containment.**

- M1 and M2 foundations are implemented for their stated scope.
- M3 lifecycle, process, IPC, supervision, persistence, and runtime attachment foundations are substantially implemented. Final Host composition and cross-platform startup reattachment verification remain.
- M4 Bootstrap Protocol v2 framing, handshake, session sequencing, typed dispatch, and connection-owner primitives are merged. Full Host composition and end-to-end adversarial connection lifecycle tests remain.
- M5 Linux systemd-service containment has progressed from architecture into concrete provisioning, Host placement, delegated controller enablement, generation-scoped cgroups, worker preparation, authenticated payload delegation, independent broker lifecycle, Host authorization-state publication, and owner-death recovery.
- PR #233 is merged. It adds the concrete Linux systemd owner-death generation remover, recovery-only SQLite state adapter, root recovery process, and required systemd oneshot ordering before Host startup.
- The selected Linux privilege model is **root Host with unprivileged, per-runtime Bootstrap and Payload identities**. Root is reserved for trusted platform processes; it does not imply that Plugin code runs as root.
- Linux installer integration and real systemd+cgroup v2 smoke/E2E validation remain. Desktop-mode recovery, Windows containment, and macOS native payload containment are not complete.
- M6 full Host/runtime composition and end-to-end lifecycle integration remain.

The merged Linux work is a set of concrete primitives and a systemd-service recovery path; it is not yet proof that the complete installer-to-runtime workflow is operational or that all platforms are supported.

## Milestone overview

| Milestone | Scope | Current status |
|---|---|---|
| M1 | Plugin domain, registry, discovery, installation, trust, and recovery | Done |
| M2 | Capability contracts, schemas, catalog, and dependency evaluation | Done |
| M3 | Lifecycle persistence, worker process, IPC, supervision, and runtime attachment foundations | In progress — final Host composition and cross-platform reattachment verification remain |
| M4 | Bootstrap Protocol v2 handshake, session, framing, and connection | In progress — Host composition and end-to-end adversarial lifecycle tests remain |
| M5 | OS-enforced runtime and payload containment, including Linux owner-death recovery | In progress — Linux systemd-service path implemented; installer/E2E and other platforms remain |
| M6 | Host composition, startup reattachment, end-to-end and SDK integration | Pending integration |

---

## M1 — Plugin domain, registry, installation, and trust

**Goal:** A Plugin artifact can be described, verified, installed, discovered, and recovered without coupling the domain to transport or SDK-generated types.

### Work

- [x] Define Plugin identity, version, Manifest, and artifact descriptor contracts.
- [x] Define signed artifact verification and trust model.
- [x] Define bounded ZIP extraction and package path protections.
- [x] Implement installation staging, verification, promotion, and durable operation records.
- [x] Implement quarantine and interrupted-installation recovery.
- [x] Integrate startup recovery before discovery.
- [x] Add cross-process storage/recovery coordination.
- [x] Define quarantine retention policy.

### Exit criteria

- Installation verifies artifact integrity and signature before promotion.
- Filesystem operations are bounded and confined to the Plugin storage root.
- Interrupted operations recover deterministically or fail closed into quarantine.
- Discovery never treats unverified artifacts as trusted installed Plugins.

**Status: Done for the foundation scope.** Continue to treat production distribution operations and operational monitoring as separate hardening work.

## M2 — Capability contracts and dependency evaluation

**Goal:** Plugin capabilities are declared, validated, versioned, discoverable, and evaluated without allowing declarations to grant authority.

### Work

- [x] Define provider-neutral capability IDs and SemVer contracts.
- [x] Define bounded JSON Schema validation and package-confined schema references.
- [x] Validate capability declarations against verified artifact metadata.
- [x] Persist verified capability contracts through installation/recovery.
- [x] Implement request/response contract validation.
- [x] Implement capability catalog and deterministic discovery.
- [x] Implement dependency graph evaluation, including required-cycle detection.
- [x] Distinguish Plugin-owned capabilities from Core-owned `io.pride` capabilities.
- [x] Keep provider selection, workflow orchestration, and authorization in Core.

### Exit criteria

- Only verified declarations enter the trusted capability catalog.
- Unknown declarations remain inert.
- Dependency evaluation is deterministic and bounded.
- Capability declarations and permission IDs never become authorization grants.

**Status: Done for the foundation scope.**

## M3 — Lifecycle and runtime process foundations

**Goal:** The Module can durably coordinate Plugin lifecycle intent while the Host owns process creation, authenticated IPC, supervision, and runtime attachment.

### Work

- [x] Define desired state, runtime observation, and lifecycle operation phases.
- [x] Define lifecycle ports and Core-owned authorization boundary.
- [x] Implement durable lifecycle repository, operation lease, and fencing.
- [x] Implement lifecycle recovery for expired/nonterminal operations.
- [x] Define RuntimePort and worker supervision contracts.
- [x] Implement confined worker executable preparation.
- [x] Implement platform IPC transports and authenticated startup handshake.
- [x] Implement graceful worker shutdown and forced termination behavior.
- [x] Integrate process supervisor with lifecycle RuntimePort.
- [x] Define Host runtime composition and startup reattachment architecture.
- [x] Implement persistent runtime attachment records.
- [x] Implement process-generation identity verification for Linux, macOS, and Windows.
- [x] Implement reusable Unix peer listener and Windows named-pipe listener.
- [x] Add a Host-owned Bootstrap connection owner with generation-safe replacement and shutdown cleanup — [PR #165](https://github.com/Fatih918/Project-Pride/pull/165).
- [ ] Complete Host composition that binds attachment persistence, supervisor, IPC listener, and Bootstrap connection lifecycle. This depends on separating immutable AttachmentGeneration from mutable repository Revision (PLR-ADR-0009).
- [ ] Complete startup reattachment/reconciliation integration tests across supported platforms.
- [ ] Verify crash/restart behavior against the architecture decisions, including stale attachment and uncertain runtime states.

### Exit criteria

- Lifecycle state and operation intent survive Host restart.
- Runtime identity is tied to a verifiable process generation, not a reusable PID alone.
- IPC peers are authenticated before trusted protocol messages are accepted.
- Host can reconcile persisted runtime attachments without blindly replaying authorization.
- Unknown or unverifiable runtime state fails closed and is surfaced for recovery.

**Status: In progress.** The individual foundations exist; composition and recovery behavior still need integrated verification.

## M4 — Bootstrap Protocol v2

**Goal:** Establish a dedicated, strictly validated Host ↔ Bootstrap control channel without changing Runtime IPC v1.

### Work

- [x] Define Bootstrap Protocol v2 contract and message model.
- [x] Define strict envelope/body validation and bounded frame format.
- [x] Implement bounded message framing.
- [x] Implement Host and Bootstrap handshake state machines.
- [x] Bind fresh challenge and session identity to the authenticated connection.
- [x] Implement per-session inbound/outbound sequence tracking.
- [x] Integrate established session sequencing.
- [x] Complete framed session transport and pass CI — [PR #159](https://github.com/Fatih918/Project-Pride/pull/159).
- [x] Implement a typed message dispatcher over the established session transport.
- [x] Define and enforce message/state compatibility for status, activation, deactivation, heartbeat, and shutdown flows.
- [ ] Integrate Bootstrap v2 connection lifecycle into Host composition. The owner primitive exists in [PR #165](https://github.com/Fatih918/Project-Pride/pull/165); persistence integration must use the stable AttachmentGeneration defined by PLR-ADR-0009.
- [x] Add dispatcher-level adversarial regression tests for connection identity binding, fatal errors, operation completion proof, and shutdown acknowledgement correlation.
- [ ] Add end-to-end adversarial tests for malformed messages, invalid transitions, disconnects, replay, and concurrent operations.

### Boundary rules

- Runtime IPC v1 remains separate and unchanged.
- Host owns endpoint creation and OS peer authentication.
- Core remains the sole authorization authority.
- Bootstrap validates its immutable configuration and reports state; it does not grant permissions.
- A new authenticated connection requires a fresh challenge and session.
- No Plugin payload may execute before the required authorization and containment gates pass.

### Exit criteria

- Handshake, session binding, sequencing, and framing are tested as one connection lifecycle.
- Invalid protocol input or transport failure fails closed and invalidates the session.
- Message dispatch cannot bypass protocol validation or lifecycle state constraints.
- No protocol path introduces arbitrary shell, path, environment, credential, or policy injection.

**Status: In progress.** Framed transport, typed dispatch, connection adapter, failure-path tests, and a generation-safe connection owner are merged. Persisted attachment integration, Host lifecycle coordination, and end-to-end adversarial tests remain.

## M5 — OS-enforced runtime and payload containment

**Goal:** The Host runtime and Plugin payload occupy independently controllable containment boundaries. A Bootstrap failure must not prevent the Host from terminating the entire runtime; Bootstrap must be able to terminate its payload boundary without terminating itself. A Host crash must not leave an authorized or running orphan generation.

### Linux systemd-service implementation

- [x] Define the two-boundary containment contract.
- [x] Review Linux cgroup v2 containment architecture.
- [x] Implement durable Host-owned cgroup binding records and generation-aware resolution.
- [x] Implement Linux cgroup v2 launch boundary using CLONE_INTO_CGROUP; verify attachment before accepting the process.
- [x] Implement binding revocation during runtime cleanup and Host restart recovery.
- [x] Coordinate cgroup provisioning, verification, and durable binding publication.
- [x] Verify exact active delegated systemd unit, required controllers, service-root membership, and Host placement prerequisites.
- [x] Provision and verify the fixed host-control cgroup before Host placement.
- [x] Place the Host inside host-control before Plugin recovery/discovery.
- [x] Enable and read back delegated cpu, memory, pids, and io controllers.
- [x] Provision generation-scoped runtime cgroups and resource limits.
- [x] Gate worker preparation on verified systemd cgroup provisioning.
- [x] Add peer-authenticated payload delegation broker using kernel SO_PEERCRED.
- [x] Add filesystem Unix-socket lifecycle and independent systemd broker service.
- [x] Publish fresh Host session identity and exact current runtime identity assignments for broker authorization.
- [x] Provision isolated per-runtime Bootstrap and Payload OS accounts; keep their identities unprivileged and distinct.
- [x] Coordinate account/broker configuration reconciliation under the installation operation lock.
- [x] Require a fresh payload-broker Host session after startup recovery and before Plugin discovery.
- [x] Add owner-death recovery coordinator with revoke-before-cleanup and retryable failure semantics.
- [x] Implement concrete generation-scoped cgroup v2 removal, recursive emptiness verification, and recovery-only SQLite state updates without schema migration.
- [x] Add root-owned recovery process and systemd oneshot ordering before pride-host.service; require Host MainPID=0 and inactive/failed state before cleanup — [PR #233](https://github.com/Fatih918/Project-Pride/pull/233).
- [x] Adopt the Linux privilege decision: Host and trusted platform services run as root; Plugin Bootstrap and Payload processes remain unprivileged.
- [ ] Integrate installer provisioning for recovery binary/unit/config, root-owned storage, database schema v2, broker config, assignment file, OS accounts/groups, and Host drop-in/dependencies.
- [ ] Verify Host and recovery process use the exact same persistent recovery-lock path and storage root in the installed deployment.
- [ ] Run Linux systemd+cgroup v2 integration smoke tests on a real supported Linux environment.
- [ ] Run crash/restart E2E: Host crash → systemd process termination → authority revoke → cgroup.kill → recursive empty proof → generation removal → REMOVED → Host startup.
- [ ] Validate failure/retry behavior for interrupted recovery, unavailable systemd, stale bindings, DB errors, and cgroup removal errors.
- [ ] Verify first-install, upgrade, rollback, and uninstall ordering; do not enable Host startup dependency before schema v2 and recovery prerequisites are installed.

### Other platform containment

- [x] Review Windows nested Job Object containment architecture.
- [x] Review macOS feasibility and document current limitations.
- [ ] Implement Windows outer and inner nested Job Object boundaries.
- [ ] Verify Windows kill-on-close, no-breakaway behavior, effective limits, handle isolation, and supported OS build requirements.
- [ ] Complete Windows adversarial containment and lifecycle/cleanup tests.
- [ ] Define and implement a supported macOS containment mechanism, or explicitly keep native payload activation disabled.
- [ ] Complete cross-platform conformance tests against the shared containment contract.
- [ ] Define the initial supported platform profile and explicitly reject unsupported activation paths.

### Security and activation boundary

- [x] Keep normal payload-broker authorization separate from owner-death recovery; normal requests still require the exact active Host session.
- [x] Keep activation deny-by-default; provisioning cgroups or publishing broker identity state does not itself authorize Plugin execution.
- [ ] Prove race-free payload placement before any untrusted payload code executes across each supported platform.
- [ ] Verify that Host root privilege never propagates to Plugin Bootstrap or Payload identities.
- [ ] Prove resource limits, process termination, and authority restrictions through kernel-observed evidence rather than configuration-only assertions.

### Exit criteria

- Untrusted payload code cannot execute before assignment to its required inner boundary.
- Host can terminate the complete runtime tree independently of Bootstrap cooperation.
- Bootstrap can terminate the payload boundary independently.
- Host crash recovery revokes authority before cleanup and records REMOVED only after kernel-observed termination, recursive emptiness, and successful cgroup removal.
- Recovery and Host startup serialize through the same trusted lock and storage configuration.
- Resource limits and authority restrictions are enforced, not merely documented.
- Each supported platform passes adversarial and lifecycle tests; unsupported platforms fail closed.

**Status: In progress.** Linux systemd-service primitives and concrete owner-death recovery are merged through PR #233. The installer and real-environment E2E path are not yet proven. Desktop-mode recovery, Windows containment, and macOS native payload containment remain incomplete. A green unit-test suite does not establish deployment readiness or production support.

## M6 — Host composition and end-to-end integration

**Goal:** Deliver one coherent runtime path across Core, Plugin Module, Host, Bootstrap, Worker, and SDK boundaries.

### Work

- [ ] Compose Plugin Module lifecycle service with Host RuntimePort and supervisor.
- [ ] Compose authenticated IPC listener with Bootstrap v2 handshake and SessionConn.
- [ ] Add the typed Bootstrap dispatcher and lifecycle operation coordinator.
- [ ] Persist and reconcile runtime attachment state during startup.
- [ ] Enforce Core authorization before state-changing operations.
- [ ] Ensure durable operation intent is recorded before activation/deactivation side effects.
- [ ] Verify activation only occurs after identity, handshake, authorization, and containment gates pass.
- [ ] Verify deactivation confirms payload boundary termination before reporting Dormant.
- [ ] Verify disconnect/crash recovery and uncertain-state handling.
- [ ] Add end-to-end tests for install → discover → authorize → activate → communicate → deactivate → recover.
- [ ] Verify SDK discovery and lifecycle integration through the official SDK boundary.
- [ ] Verify no SDK ↔ SDK circular dependency and no generated transport types leak into the domain.
- [ ] Run full repository tests, race tests where applicable, platform CI, static analysis, and protocol/containment adversarial suites.

### Exit criteria

- A verified Plugin can traverse the complete managed lifecycle through supported contracts.
- Authorization remains Core-owned and fail-closed.
- Runtime and payload containment are enforced on every platform advertised as supported.
- Restart, crash, disconnect, and partial-operation behavior are deterministic and recoverable.
- SDK callers use stable contracts rather than implementation-specific Host internals.
- CI and integration evidence supports every claimed platform capability.

**Status: Pending.**

---

## Post-foundation hardening (not part of the foundation completion gate)

These items should be tracked after M1–M6 acceptance or as separate release-readiness work:

- [ ] Security review and threat-model refresh.
- [ ] Fuzzing and property-based testing for protocol, parsers, schemas, and lifecycle transitions.
- [ ] Runtime observability, structured audit events, and diagnostics.
- [ ] Resource-limit tuning and operational policy.
- [ ] Upgrade/rollback and long-running runtime maintenance policies.
- [ ] Packaging, release automation, and supported-platform documentation.
- [ ] Performance, load, and reliability testing.

## Dependency order and working rules

1. Complete Linux installer provisioning and verify the shared root-owned storage/lock configuration.
2. Run Linux systemd+cgroup v2 owner-death recovery smoke and crash/restart E2E tests.
3. Implement and prove Windows containment; define the supported macOS activation boundary.
4. Complete Bootstrap dispatcher, attachment persistence, and lifecycle integration in Host composition.
5. Complete cross-platform startup reattachment and end-to-end lifecycle verification.
6. Verify SDK integration against the final Module/Host contracts.

Working rules:

- Do not start dependent implementation PRs before their prerequisite PR is merged, unless explicitly approved as parallel work.
- Every PR should state which roadmap checkboxes it advances and include test evidence.
- Update this roadmap in the same PR that completes a milestone or changes its acceptance criteria.
- A merged design document does not count as an implementation checkbox.
- Do not claim a platform is supported until its containment and adversarial acceptance gates pass.
- Do not implement a second authorization engine in Plugin Module; Core remains the authorization authority.
- Do not mix Bootstrap Protocol v2 with Runtime IPC v1.

## Completion definition

The **Plugin Module foundation is complete** only when M1–M6 exit criteria are satisfied for the explicitly supported platform profile. A green unit-test suite alone is insufficient: containment, recovery, Host composition, SDK integration, and end-to-end evidence are mandatory.
