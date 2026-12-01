# ADR-014 — Terminal-First Interface and Replaceable UI Architecture

**Status:** Proposed  
**Date:** 2026-12-01  
**Category:** Architecture  
**Decision ID:** ADR-014  
**Related:** ADR-003 — Official Interface as the Platform Interaction Layer; ADR-013 — Unlimited Plugin Extensibility and Composition

---

## 1. Context

PRIDE is intended to support a broad range of hardware, deployment environments, user preferences, and independently developed interface implementations.

A platform whose normal operation depends on one graphical interface creates unnecessary coupling between platform availability and presentation technology. It also creates a recovery risk: if a selected replacement interface fails, the user may lose the ability to administer or recover the platform.

PRIDE already defines the Official Interface as a replaceable interaction contract. ADR-003 establishes the contract and the need for an independent trusted recovery path; ADR-013 establishes that a compliant Passive Plugin may replace the built-in interface implementation.

Those decisions need a concrete baseline model. PRIDE requires a minimal interaction surface that does not depend on a graphical UI Plugin, remains usable on resource-constrained systems, and provides a recovery path when a selected visual interface is unavailable.

The architecture must also distinguish an interactive terminal experience from headless operation. A terminal is an interface; headless operation is a mode in which no interactive interface is attached.

## 2. Decision

PRIDE adopts a **Terminal-First Interface Architecture**.

The platform distribution MUST provide a minimal, trusted Terminal Interface as the baseline interface implementation. The Terminal Interface MUST remain independently available regardless of which optional interface is selected.

Graphical and other rich user experiences MAY be supplied by replaceable interface implementations, including compliant Passive UI Plugins. Such implementations are optional and MUST NOT become prerequisites for Core startup, platform administration, or recovery.

The Official Interface remains the canonical, technology-neutral interaction contract. Terminal and visual interfaces are implementations or interaction surfaces of that contract; neither owns platform workflows or authorization authority.

The Terminal Interface is a platform-provided, trusted component. It is not a Plugin, is not part of Core's authorization authority, and MUST communicate with platform services only through supported contracts.

## 3. Interface Model

PRIDE distinguishes three concepts:

### 3.1 Terminal Interface — Baseline

The Terminal Interface is the minimal interactive interface shipped with the platform distribution.

It provides a stable way to initialize, inspect, configure, operate, and recover PRIDE without requiring a graphical environment or a visual UI Plugin.

The Terminal Interface MUST:
- Be available on first launch.
- Remain independently launchable when a selected visual interface fails or is unavailable.
- Provide access to essential platform status, interface selection, Plugin administration, configuration, and recovery workflows, subject to authorization.
- Use supported platform contracts rather than private Core or Module internals.
- Have bounded resource requirements appropriate for resource-constrained environments.
- Remain usable without requiring a browser engine, GPU acceleration, or a graphical desktop session.

The Terminal Interface is not required to reproduce every optional visual feature. It must provide the essential administrative and operational controls needed to keep the platform usable and recoverable.

### 3.2 Optional Visual Interface

A visual interface is an optional implementation of the Official Interface contract. It may be shipped by PRIDE or provided by a compliant Passive UI Plugin.

A visual interface MAY provide richer navigation, visualization, dashboards, workspace composition, and other presentation capabilities.

A visual interface MUST NOT:
- Become a dependency of Core initialization or essential platform services.
- Own platform workflow orchestration, identity, trust, or authorization decisions.
- Disable, replace, impersonate, or exclusively control the trusted Terminal recovery path.
- Require the Terminal Interface to delegate privileged authority to it.
- Bypass supported SDKs, APIs, or platform contracts.

The user may select a compatible visual interface as the primary interactive experience. This selection does not remove the Terminal Interface.

### 3.3 Headless Operation

Headless operation is a separate supported operating mode in which PRIDE runs without an attached interactive interface.

Headless operation MUST NOT be treated as synonymous with Terminal Interface mode. A headless deployment may be controlled through explicitly supported automation, service-management, or remote administration boundaries.

A headless deployment MUST NOT implicitly expose an unauthenticated remote terminal, shell, or administrative endpoint.

## 4. First-Launch Experience

On an interactive first launch, PRIDE MUST provide the Terminal Interface as the initial baseline experience.

The initial experience should allow the user to:
1. Inspect basic platform readiness and environment information.
2. Continue using PRIDE in Terminal mode.
3. Discover compatible optional visual interfaces.
4. Select and activate a visual interface through the governed platform mechanism.
5. Keep the Terminal Interface as the primary experience if preferred.

The platform MAY provide hardware or environment information to help the user choose an appropriate experience. It MUST NOT silently make an irreversible interface choice based only on a hardware heuristic.

The user remains in control of whether to use a visual interface. Failure to install, activate, or start an optional visual interface MUST NOT prevent access to the Terminal Interface.

## 5. Interface Selection and User Preference

The platform maintains an explicit selected-interface preference through a Core-owned configuration boundary.

The selection model MUST distinguish:
- The selected primary interface.
- The known-good baseline Terminal Interface.
- The health/readiness state of the selected implementation.
- The user's preference to keep an interface selected (pin/lock preference).
- The effective interface currently available after compatibility and health evaluation.

A user MAY pin a selected visual interface so that PRIDE does not repeatedly prompt for an interface choice. Pinning is a user preference, not a security grant or an irreversible lock.

Pinning MUST NOT:
- Prevent the user from explicitly switching to Terminal.
- Prevent recovery from an unavailable, incompatible, or failed interface.
- Override Core authorization, compatibility checks, or platform policy.
- Cause PRIDE to keep launching an implementation that has failed mandatory health or compatibility checks.

The Terminal Interface MUST expose a supported way to inspect and change the selected interface, including when the selected visual interface cannot start.

The detailed selection state machine, configuration schema, activation protocol, and health-check semantics are implementation specifications and are not defined by this ADR.

## 6. Failure, Fallback, and Recovery

The selected visual interface is not a trusted recovery authority.

If the selected interface is missing, incompatible, fails startup, becomes unhealthy under the applicable policy, or cannot be safely activated, PRIDE MUST preserve or restore access to the Terminal Interface.

The platform MUST provide an independent recovery path that can:
- Select Terminal as the active interface.
- Deactivate a failed or incompatible replacement interface where safe.
- Inspect bounded diagnostic and readiness information.
- Restore a known-good interface selection.
- Access essential Plugin and platform administration workflows subject to authorization.

The recovery path MUST NOT depend exclusively on the selected visual interface, its Plugin process, or its private storage.

A failure in an optional interface MUST NOT corrupt the persisted interface preference in a way that makes the baseline recovery path inaccessible. The platform should preserve the user's preferred selection for later inspection, while recording that the effective interface has fallen back to Terminal.

The exact process supervision, crash detection, rollback, and recovery implementation must be specified separately.

## 7. Ownership and Boundaries

| Responsibility | Owner |
|---|---|
| Platform workflow, identity, trust, and authorization authority | Core |
| Selected-interface preference and platform configuration authority | Core configuration boundary |
| Official Interface interaction contract | Platform architecture |
| Terminal Interface implementation | Trusted platform-distributed component |
| Visual interface implementation | Built-in implementation or compliant UI Plugin |
| Plugin discovery, validation, installation, and lifecycle | Plugin Module |
| Interface process lifecycle and runtime enforcement | Host/runtime governance under applicable contracts |
| Presentation and user interaction | Currently selected interface |
| Recovery independent of the selected UI Plugin | Trusted platform/Host path, accessible through Terminal |

The Terminal Interface MUST NOT become a second Core or duplicate Core policy. It is a client of platform contracts.

The Plugin Module may discover and manage UI Plugins according to its existing responsibilities, but it does not own the platform's final interface-selection authority or authorization decisions.

A UI Plugin's category or declaration does not itself grant permission to become the selected primary interface. Selection remains governed by platform compatibility and authorization mechanisms.

## 8. Resource-Constrained Environments

The Terminal Interface establishes a supported low-overhead interaction path.

PRIDE MUST NOT require a graphical UI Plugin merely to remain operational on systems with limited memory, CPU, graphics capability, or no desktop environment.

The platform MAY expose interface resource requirements and compatibility metadata so users can make informed choices. Resource suitability does not replace security, compatibility, or authorization checks.

This ADR does not prescribe numeric minimum hardware requirements or guarantee that every Plugin or platform workload will run on low-specification hardware. It guarantees that the baseline interaction path does not inherently require the optional graphical interface stack.

## 9. Security and Trust Invariants

1. Terminal remains available independently of optional UI Plugin health.
2. Terminal and visual interfaces use supported platform contracts.
3. Neither interface implementation becomes the authority for Core workflow or authorization.
4. Interface selection and pinning do not grant permissions.
5. A visual interface cannot disable or exclusively control the trusted recovery path.
6. A Plugin cannot become the primary interface solely by declaring a category or capability.
7. Headless operation does not implicitly enable unauthenticated remote administration.
8. Failure or removal of an optional interface does not make essential platform administration unreachable.
9. Terminal commands that cause privileged or destructive effects remain subject to Core authorization and applicable user-confirmation policy.
10. The Terminal Interface does not imply unrestricted operating-system shell access to Plugins or to untrusted callers.

## 10. Relationship With Existing Decisions

### ADR-003 — Official Interface as the Platform Interaction Layer

This ADR refines ADR-003 by defining the Terminal Interface as the trusted baseline implementation and making the independent recovery path concretely accessible through it.

ADR-003 remains authoritative for the canonical Official Interface contract, presentation/workflow separation, and the principle that a replacement interface cannot take over Core workflow or authorization.

### ADR-013 — Unlimited Plugin Extensibility and Composition

This ADR operationalizes the replaceable-interface direction in ADR-013. Visual UI implementations remain replaceable Plugin implementations, while the baseline Terminal Interface and recovery path remain platform-provided and independently available.

This ADR does not reduce the replaceability of eligible non-Core components. It defines a protected baseline interaction and recovery mechanism that prevents interface replacement from becoming platform lockout.

## 11. Consequences

### Positive

- PRIDE remains operable without a graphical environment.
- Resource-constrained users have a first-class interaction path.
- Optional visual interfaces cannot become a single point of failure for platform administration.
- Users can choose a richer experience without permanently losing the baseline interface.
- Interface implementations can evolve independently from Core workflows and services.
- Headless deployments have a clearly separated architectural model.
- The platform gains a consistent recovery path for UI Plugin failure.

### Trade-offs and Risks

- The platform must maintain a minimal Terminal experience alongside optional visual interfaces.
- Essential administrative workflows must be designed for terminal usability.
- Interface selection, readiness, fallback, and recovery require explicit contracts and testing.
- Maintaining two interaction surfaces increases documentation and conformance work.
- Terminal commands require careful authorization and input validation; a terminal must not become an unrestricted privileged backdoor.

These trade-offs are accepted because platform operability and recoverability must not depend on a replaceable presentation implementation.

## 12. Required Follow-up

This ADR establishes architectural direction. It does not claim that the following mechanisms are already implemented.

Follow-up work should define:
1. The Terminal command and interaction contract for essential platform operations.
2. The interface selection and pinning configuration model.
3. Interface compatibility, registration, activation, and conflict-resolution rules.
4. Interface health/readiness and fallback state transitions.
5. The independent recovery entry point and its Host integration.
6. The minimum required interaction profile for compliant visual UI Plugins.
7. Headless administration and automation boundaries.
8. Conformance and adversarial tests for UI failure, recovery, authorization, and selection persistence.

These contracts should be designed before implementation. They must preserve the existing Core, Plugin Module, SDK, lifecycle, and runtime ownership boundaries.

## 13. Explicit Non-Goals

This ADR does not:
- Define a terminal command grammar or shell implementation.
- Require a particular terminal UI library, visual framework, rendering engine, or desktop toolkit.
- Require every visual interface to reproduce every Terminal command or every optional feature.
- Make the Terminal Interface part of Core's authorization or workflow implementation.
- Make the Terminal Interface a Plugin.
- Authorize a visual UI Plugin to control platform security or recovery.
- Define the detailed Plugin permission system; Core remains the sole authorization authority.
- Require automatic hardware benchmarking or automatic interface selection.
- Define remote shell access or expose a network administration protocol.
- Claim that current interface replacement, fallback, or recovery mechanisms are already implemented.

## 14. Decision Outcome

PRIDE shall provide a trusted Terminal Interface as its baseline interactive experience and recovery path, while allowing optional visual interfaces to be selected, replaced, or disabled through governed platform contracts.

The platform must remain usable without a graphical interface and recoverable without relying on the currently selected UI implementation.

**The interface may change. The platform must remain operable.**
