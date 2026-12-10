# ADR-015 — Single Host Platform Composition Architecture

**Status:** Accepted  
**Date:** 2026-12-08  
**Category:** Platform Architecture  
**Decision ID:** ADR-015  
**Decision owner:** PRIDE project owner  
**Related:** ADR-003 — Official Interface as the Platform Interaction Layer; ADR-005 — Execution Architecture; ADR-010 — PRIDE SDK Ecosystem Architecture; ADR-013 — Unlimited Plugin Extensibility and Composition; ADR-014 — Terminal-First Interface and Replaceable UI Architecture; PLR-ADR-0007; PLR-LINUX-ADR-0001

---

## 1. Context

PRIDE is intended to operate as one coherent platform. Its Core, platform Modules, SDKs, Plugins, and user-facing interfaces must work together under one consistent platform identity, lifecycle, policy model, and operational boundary.

The repository currently contains independently developed platform Modules and substantial Plugin runtime infrastructure. The Plugin Module defines production Host integration contracts and platform-specific support processes, but the repository does not yet provide a complete application-level Host executable and composition root.

Without an explicit platform Host decision, several architectural risks emerge:

- Each Module or interface could begin creating its own application lifecycle.
- Multiple application entry points could independently initialize shared platform state.
- Interfaces could become coupled to Module internals or take over workflow responsibilities.
- Platform startup, readiness, shutdown, recovery, and resource ownership could become fragmented.
- A future Desktop Host, Server Host, or CLI Host could accidentally become a separate implementation of the platform rather than another deployment mode of the same platform.

PRIDE needs one canonical Host responsible for composing and operating the platform while preserving the existing separation between Core, Modules, SDKs, Plugins, and interfaces.

## 2. Decision

PRIDE adopts a **Single Host, Modular Core, Multi-Interface Architecture**.

PRIDE SHALL have one canonical platform Host implementation, owned by the `Project-Pride` repository.

The Host is the platform application's composition root and lifecycle authority. It constructs and connects the Core and the required platform Modules through their supported contracts, manages platform startup and shutdown, evaluates readiness, and owns the host-side operating-system integration required by the active deployment profile.

The Core remains the platform kernel and cross-domain workflow, policy, identity, authorization, capability-governance, and orchestration authority.

Modules remain independently bounded domain implementations. SDKs remain communication contracts. Interfaces remain clients of the platform interaction contracts. Plugins remain extensions and MUST NOT become alternative platform Hosts.

The single-Host decision is a logical platform ownership decision. It does **not** require every component to execute in one operating-system process.

## 3. Logical Architecture

The canonical composition is:

```text
                 PRIDE Distribution
                         |
                         v
                  PRIDE Host
           Composition + Lifecycle Owner
                         |
             +-----------+-----------+
             |                       |
             v                       v
         PRIDE Core            Host Infrastructure
      Platform Kernel       OS / Process / Storage /
      Workflow & Policy       IPC / Recovery Adapters
             |
             v
      Platform Module Contracts
             |
   +---------+---------+----------+---------+
   |         |         |          |         |
   v         v         v          v         v
 Plugin     MCP       AI       Memory    Other
 Module   Module    Module     Module    Modules
   |         |         |          |
   v         v         v          v
 Implementations / Runtimes / External Integrations

             PRIDE Host Interaction Boundary
                         |
       +-----------------+------------------+
       |                 |                  |
       v                 v                  v
   Terminal         Selected Visual     Supported API /
   Interface        Interface           CLI Adapters
```

This diagram expresses logical ownership and dependency direction. It does not prescribe that all Modules use in-process calls or that all platform infrastructure shares one process.

## 4. Host Responsibilities

The PRIDE Host owns the application-level composition and lifecycle responsibilities.

The Host MUST:

1. Provide the canonical platform application entry point for a supported distribution.
2. Load and validate Host and deployment-profile configuration.
3. Construct Core services and required Module adapters through supported contracts.
4. Establish dependencies in an explicit, deterministic startup order.
5. Initialize shared platform resources with clear ownership and cleanup obligations.
6. Keep platform operations unavailable until their required initialization and recovery gates succeed.
7. Coordinate graceful shutdown, stop accepting new work, drain or cancel in-flight operations according to policy, and shut down owned components in reverse dependency order.
8. Own host-side process supervision, OS containment adapters, local IPC endpoints, and trusted recovery integration where required by the deployment profile.
9. Expose supported interaction boundaries to Terminal, visual, API, and CLI clients.
10. Report readiness and failure states without treating an unverified or unknown subsystem as ready.

The Host MUST NOT:

- Absorb domain-specific business logic owned by Core or a Module.
- Replace Core workflow orchestration or authorization decisions.
- Reimplement Plugin Module lifecycle, registry, discovery, installation, or recovery rules.
- Implement MCP protocol behavior as part of Plugin Module.
- Allow an interface to bypass Core-owned workflow or authorization boundaries.
- Treat successful Module construction as proof that Plugin runtime activation is safe.
- Enable a capability merely because a deployment configuration requests it.

## 5. Core and Module Ownership

### 5.1 Core

Core remains the platform kernel. It owns platform-level workflow orchestration, identity and principal context, authorization and policy decisions, capability governance, and cross-domain coordination as defined by existing ADRs.

The Host constructs and operates Core. The Host does not become a second Core.

### 5.2 Modules

Each Module owns its domain behavior and domain-specific lifecycle invariants.

The Host may construct Module implementations, provide adapters, supply platform dependencies, and coordinate application-level startup and shutdown. It MUST NOT bypass a Module's public contracts to manipulate its private state.

The Plugin Module remains the owner of Plugin-specific registry, discovery, installation, and lifecycle semantics. The Host remains the owner of the application process, OS containment, host session, and host-level supervision mechanisms.

The MCP Module remains a sibling of Plugin Module under `Modules/`. MCP is a protocol integration boundary, not a Plugin Module subcomponent and not an alternative Host.

### 5.3 SDKs

SDKs define supported communication contracts for their respective domains. The Host and Modules may use those contracts where appropriate, but SDKs do not become application composition roots or cross-domain workflow orchestrators.

Communication may be in-process or use an authenticated transport when a process boundary is required. The transport choice MUST NOT change domain ownership or authorization authority.

## 6. Single Host Does Not Mean Single Process

The canonical Host is one logical platform authority, not a requirement for one PID or one executable process for every trusted component.

Separate processes MAY exist when required for:

- Untrusted Plugin Bootstrap and Payload isolation.
- Privileged or independently supervised recovery.
- Payload delegation and containment brokering.
- Other narrowly scoped operating-system responsibilities that require a separate security or failure boundary.

Such processes are Host-managed platform support processes. They MUST have explicit ownership, authentication, authorization, lifecycle, and recovery contracts. They MUST NOT expose an independent platform Core or establish a competing platform identity.

In particular:

- Plugin Bootstrap and Payload processes remain isolated and unprivileged according to the applicable platform containment profile.
- A trusted recovery service or payload broker is a supporting authority with a narrowly scoped responsibility, not a second PRIDE Host.
- A process boundary MUST NOT be removed merely to make the architecture appear to be a single-process application.

## 7. Deployment Profiles

PRIDE SHALL maintain one Host implementation with explicit deployment profiles.

Examples include:

- Linux systemd-managed service.
- Linux desktop application.
- Other supported operating-system deployment modes as their platform-specific contracts become available.
- Headless operation.

A deployment profile describes how the same Host is launched, supervised, configured, and connected to operating-system facilities. It does not define a separate Host architecture or permit weaker security guarantees.

The selected Linux deployment direction continues to support both systemd-service and desktop experiences. Their containment and recovery capabilities are evaluated independently. The Linux root-Host privilege decision applies only to the deployment profile for which it was accepted; it MUST NOT be generalized to every desktop or operating-system mode.

A deployment mode may provide platform management, interface access, and non-runtime capabilities while Plugin runtime activation remains disabled. Runtime activation is authorized only by a verified, named containment profile and the applicable Core authorization gates.

No deployment profile may enable Plugin execution through configuration alone or silently fall back to weaker process containment.

## 8. Multi-Interface Architecture

PRIDE has one platform Host and may expose multiple interaction surfaces.

The Terminal Interface is the trusted baseline interaction surface defined by ADR-014. A selected visual interface may implement the Official Interface contract and may be supplied by PRIDE or by a compliant Passive Plugin. Supported API and CLI adapters may also provide non-graphical interaction.

These are clients or adapters of the same platform, not separate Hosts.

All interfaces MUST:

- Submit platform workflow requests through supported interaction contracts.
- Respect Core authentication, authorization, and policy.
- Present platform results and errors without claiming ownership of the underlying Module.
- Remain replaceable without changing the platform's Core or Module ownership.
- Avoid direct access to private Module internals, runtime process handles, or platform databases unless an explicit contract authorizes that access.

Failure or replacement of a visual interface MUST NOT prevent the Host from operating essential platform services or make the trusted Terminal recovery path unavailable.

Headless operation remains a deployment mode, not a second Host and not an implicit remote shell.

## 9. Startup, Readiness, and Shutdown

The Host owns the application-level lifecycle. Detailed sequencing is defined by technical specifications and Module integration contracts, but the following invariants apply.

### 9.1 Startup

- Host configuration and deployment identity are validated before privileged operations.
- Required platform trust, storage, and infrastructure dependencies are initialized before dependent Modules are exposed.
- Module initialization follows an explicit dependency order.
- Required recovery and persisted-state reconciliation complete before dependent discovery or management operations become ready.
- A failure in a required dependency prevents dependent services from becoming ready.
- Plugin discovery readiness does not imply permission to activate or execute Plugin runtimes.
- Runtime activation remains deny-by-default until every applicable containment, authorization, and lifecycle gate has verified evidence.

### 9.2 Readiness

Readiness is capability- and dependency-aware. The Host MUST distinguish at least:

- Host process started.
- Core initialized.
- Required Module initialized.
- Management or discovery surface ready.
- Runtime containment profile verified.
- Runtime activation authorized and available.

A single generic "started" state MUST NOT be treated as proof that every platform capability is safe or available.

### 9.3 Shutdown

The Host stops accepting new work before shutting down dependencies. It drains or cancels in-flight operations according to their contracts, shuts down owned components in reverse dependency order, and releases locks and resources only after the corresponding work and cleanup obligations are complete.

If cleanup or process absence cannot be verified, the Host records an unknown or recoverable state rather than claiming successful cleanup.

## 10. Repository Ownership

The `Project-Pride` repository owns the canonical Host composition implementation and its platform integration contracts.

The exact Go module placement and package layout for the Host executable MUST be decided after reviewing the existing repository module topology. This ADR does not require creating a root-level `go.mod`, moving existing Go Modules, or introducing a placeholder executable.

The production Host entry point MUST be a real composition of Core, required Modules, and host infrastructure. It MUST NOT be a stub created solely to satisfy packaging or installer expectations.

Distribution and installer work must consume the canonical Host artifact and the deployment contracts maintained in this repository. A separate distribution repository may be introduced later for release engineering, but it does not own an alternative Host implementation.

## 11. Alternatives Considered

### 11.1 Separate Host Repositories for Desktop, Server, and CLI

**Rejected.**

This would duplicate application composition, lifecycle behavior, readiness policy, and integration work. It would create opportunities for deployment-specific drift and inconsistent platform behavior.

Different deployment modes should be profiles of the same Host unless a future architectural decision establishes a compelling, incompatible requirement.

### 11.2 Each Module Owns Its Own Host

**Rejected.**

This fragments platform identity, startup ordering, shared-resource ownership, policy enforcement, and cross-domain orchestration. Modules are domain implementations, not independent platform applications.

### 11.3 One Process for Every Component

**Rejected.**

A single-process requirement would conflict with Plugin isolation, independent recovery, and OS-level security boundaries. Process separation remains necessary where it provides a meaningful security or reliability boundary.

### 11.4 Host as the Core

**Rejected.**

The Host and Core have different responsibilities. The Host composes and operates the application; Core owns platform-kernel policy and cross-domain workflow. Combining them would make operating-system lifecycle concerns inseparable from platform domain authority.

## 12. Consequences

### Positive

- One canonical platform entry point and application lifecycle.
- Consistent Core and Module composition across deployment modes.
- Clear separation between Host, Core, Modules, SDKs, Plugins, and interfaces.
- Less deployment-specific architecture drift.
- Interfaces remain replaceable without fragmenting the platform.
- Existing isolated helper processes remain compatible with the single-Host model.
- Future Modules can be integrated without creating new platform Hosts.

### Trade-offs

- The Host composition root becomes a critical integration boundary and requires strong lifecycle tests.
- Module dependency ordering and readiness policy must be explicit.
- A shared Host release must preserve compatibility across supported deployment profiles.
- Process-separated support services add operational and recovery complexity.
- Repository module topology must be reviewed before selecting the final Host executable location.

These trade-offs are accepted in exchange for one coherent platform identity and consistent operational behavior.

## 13. Architectural Invariants

1. PRIDE has one canonical platform Host implementation.
2. The canonical Host composition is owned by `Project-Pride`.
3. Host is the application composition root and lifecycle authority; it is not Core.
4. Core remains the platform kernel and cross-domain orchestration and authorization authority.
5. Modules retain their domain ownership and MUST be accessed through supported contracts.
6. SDKs remain communication boundaries, not application Hosts.
7. Plugins extend the platform and do not become alternative platform Hosts.
8. Terminal, visual, API, and CLI surfaces are interaction clients or adapters of the same Host.
9. One logical Host does not require one operating-system process.
10. Trusted support processes have narrowly scoped responsibilities and do not create competing platform identities.
11. Deployment profiles are modes of the same Host and MUST NOT silently weaken security guarantees.
12. Plugin runtime activation remains independently gated and fail-closed.
13. The Host executable must be a real composition, not a placeholder.

---

This ADR establishes the canonical Host ownership and composition architecture for PRIDE. Technical specifications and implementation work SHALL define the concrete package layout, lifecycle interfaces, startup graph, readiness model, and deployment artifacts without weakening these invariants.
