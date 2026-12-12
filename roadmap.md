# PRIDE Project Roadmap

> **Purpose:** Keep one authoritative, dependency-aware view of the work required to build PRIDE. This roadmap records project order, cross-module dependencies, current evidence, and acceptance gates.
>
> **Last reviewed:** 2026-12-12  
> **Status:** Active — architecture and foundational modules are still being established.  
> **Scope:** Entire PRIDE repository and its independently versioned Modules, SDKs, Core, Host, and Interfaces.

This is an execution roadmap, not a product-completion claim. A specification, ADR, adapter, mock test, or isolated package passing its unit tests does not by itself mean a Module is production-ready.

## Status rules

- [x] **Done** — the stated scope is implemented, merged, and supported by relevant verification.
- [ ] **Todo** — not implemented or not yet verified.
- **In progress** — implementation exists but its stated acceptance gate is incomplete.
- **Blocked** — work depends on a named decision, contract, or implementation.
- **Not started** — no implementation was found in the repository audit.

Never mark a milestone done merely because its documentation exists. Update this file when evidence changes, and link the PR, ADR, test report, or conformance result that justifies a status change.

---

## 1. Project direction

PRIDE is being built as a modular platform with replaceable Modules, stable SDK contracts, a governed Core, and one canonical Host composition.

The architectural direction is:

- **Single Host, Modular Core, Multi-Interface Architecture.**
- One canonical Host implementation owned by the PRIDE project.
- Core owns workflow, policy, authorization, capability governance, and orchestration; it does not absorb the domain responsibilities of other Modules.
- Each Module owns its own domain and implementation lifecycle.
- SDKs define supported communication contracts. They are not alternate Hosts or workflow orchestrators.
- Plugins extend the platform through governed capabilities and lifecycle controls; they are not independent Hosts.
- Terminal, visual UI, API, and CLI are interfaces/adapters over the same Host.
- A logical single Host may supervise separate trusted helper processes and isolated Plugin processes. “Single Host” does not mean “one OS process”.
- External protocols such as MCP are integrated through a dedicated platform Module and explicit contracts, not embedded as private implementation details inside Plugin Module.

**Architecture decisions:** ADR-015 — Single Host Platform Composition Architecture is merged (PR #236). ADR-016 — Host-Owned Workload Identity and Credential Lifecycle is accepted (PR #248); it assigns identity lifecycle ownership to Host without selecting a CA/PKI implementation.

## 2. Current repository baseline

The following is based on the repository tree, current Module roadmaps, merged PR history, and available CI/acceptance evidence reviewed on 2026-12-12. This is a repository-structure and milestone-evidence baseline, not a claim that every implementation has received a fresh line-by-line code audit. See [Roadmap Reconciliation Audit](docs/roadmap-reconciliation-audit.md) for evidence and known limits.

| Area | Observed state | Project implication |
|---|---|---|
| AI Module | Gemini runtime composition and deterministic fake-provider E2E are merged (PRs #243–244). SDK↔Module and SDK ingress mTLS/SPIFFE authorization are merged (PRs #245–247). Bounded shutdown and gRPC health/readiness are merged (PRs #251–252). Transport ceilings and caller deadline/cancellation propagation are implemented and merged (PRs #253–254). Concrete Ollama and OpenAI `text.generate` providers are registered (PRs #255 and #259); deterministic SDK E2E exists for both (PRs #256 and #259). Ollama live local SDK E2E passed (PR #257 and local acceptance evidence). Shared adapter-boundary error normalization is merged (PR #261; merge CI passed). Still open: full shared provider conformance, live Gemini verification, live OpenAI verification (opt-in and potentially billable), credential lifecycle/operations, and Host-owned identity provisioning runtime. | Continue M5 provider conformance and operational hardening; do not claim full AI Module production readiness. See [AI Module roadmap](Modules/AI_Module/roadmap.md). |
| AI SDK | Independent Go module, canonical Protobuf schema, generated SDK/Module bindings, gRPC contract, SDK server, client adapter, and test client exist. PR #240 verifies schema generation/drift. PRs #245–247 establish mTLS and exact SPIFFE identity checks; PRs #251–252 add bounded shutdown and health/readiness; PR #253 enforces message/metadata ceilings; PR #254 verifies deadline/cancellation propagation through the provider context. Merge CI for PR #261 also passed. | Continue compatibility, conformance, credential lifecycle, and Host integration work; transport baseline is implemented, not the remaining blocker. |
| Memory Module | No `Modules/Memory_Module` implementation was found. | Design and implement Memory domain before Core assumes a Memory API. |
| Memory SDK | No Memory SDK module was found. | Define stable contract before Core integration. |
| Plugin Module | Substantial domain, installation, trust, capability, lifecycle, IPC, Bootstrap, and Linux containment foundations exist. M3–M6 integration and cross-platform work remain. | Continue as a parallel security/runtime workstream; do not treat Linux progress as cross-platform readiness. |
| MCP integration | No MCP Module implementation was found. | Establish a dedicated MCP integration Module and protocol boundary. |
| Core | Core specifications exist, but no Core implementation module was found. | Build only after the dependency contracts and minimum foundations are stable. |
| Host | No canonical Host executable/composition was found. PR #249 defines the accepted workload identity provisioning protocol; PR #250's Linux systemd process-authentication design is merged. No Host identity runtime exists yet. | Do not create an empty Host placeholder. Implement the accepted identity contracts during Host composition, after Core and foundational Module dependencies are ready. |
| Interfaces | No implementation directory for the planned platform interfaces was found. | Start with a terminal/basic interface after Host contracts are real; add richer UI/API clients afterward. |

This baseline may become stale as work is merged. Re-audit before changing milestone status.

---

## 3. Dependency-aware execution order

The order below is the default critical path. Parallel workstreams are explicitly identified so that one unfinished area does not unnecessarily stop independent work.

### Phase 0 — Architecture and contract governance

**Goal:** Keep the platform's boundaries stable before implementation grows around assumptions.

- [x] Merge ADR-015 — Single Host architecture (PR #236).
- [x] Accept ADR-016 — Host-Owned Workload Identity and Credential Lifecycle (PR #248).
- [x] Accept the versioned Host Workload Identity Provisioning Contract v1 (PR #249 merged).
- [ ] Implement the Host Workload Identity Provisioning Contract v1 as part of Phase 4 Host composition; do not block Phase 1 foundational Module work on a Host runtime.
- [ ] Audit existing ADRs and specifications for conflicts with Single Host composition.
- [ ] Define a common Module lifecycle/registration contract without forcing all Modules to share internal domain models.
- [ ] Define SDK ownership, versioning, compatibility, error, timeout, and transport-security policies.
- [ ] Confirm MCP's architectural position as an independent integration Module under `Modules/`, with its protocol-specific responsibilities separated from Plugin Module.
- [ ] Maintain a dependency map showing which Module contracts Core may consume.

**Exit criteria:** No unresolved ownership ambiguity for Host, Core, Module, SDK, Plugin, MCP, Memory, or Interface boundaries.

### Phase 1 — Complete foundational Modules and SDK contracts

**Goal:** Build the platform dependencies that Core will orchestrate instead of inventing temporary internal substitutes.

#### 1A. AI Module + AI SDK

- [ ] Complete the AI workstream in [Modules/AI_Module/roadmap.md](Modules/AI_Module/roadmap.md).
- [ ] Establish at least one production-composed remote provider and one production-composed local runtime.
- [ ] Implement additional providers through the provider contract without changing Core or the public AI SDK contract.
- [x] Establish one canonical AI Protobuf schema, reproducible SDK/Module bindings, and CI drift checks (PR #240).
- [ ] Verify live Gemini SDK → AI Module execution and complete shared provider conformance for Gemini, Ollama, and OpenAI. Ollama live local SDK E2E is already verified; OpenAI has deterministic HTTP-fake SDK E2E but no live API evidence.
- [x] Add deterministic public SDK-server → AI Module → Gemini-adapter E2E evidence with a fake provider (PR #244 merged; CI passed).
- [x] Secure SDK Server → AI Module transport with TLS 1.3 mTLS (PR #245 merged).
- [x] Authorize SDK service identity using an exact SPIFFE URI SAN (PR #246).
- [x] Authenticate SDK ingress using TLS 1.3 mTLS and exact Host caller SPIFFE URI SAN (PR #247; CI passed).
- [x] Add bounded graceful shutdown to the standalone AI SDK Server (PR #251 merged; CI passed).
- [x] Add gRPC health/readiness to AI Module and SDK Server, including downstream Module connectivity reporting (PR #252 merged; CI passed).
- [x] Enforce gRPC transport ceilings and oversized-message rejection (PR #253 merged; CI passed).
- [x] Define Host ownership of certificate issuance, trust-root lifecycle, identity assignment, and rotation (ADR-016 and provisioning contract v1); runtime implementation is deferred to Phase 4 Host composition.

#### 1B. Memory Module + Memory SDK

- [ ] Define Memory domain ownership, data model, lifecycle, retention/deletion, indexing, retrieval, and security boundaries.
- [ ] Define the public Memory SDK contract before Core integration.
- [ ] Implement the Memory Module foundation behind that contract.
- [ ] Add persistence and retrieval conformance tests.
- [ ] Define how Core requests context/retrieval without making Core the owner of Memory storage or indexing.

#### 1C. MCP Module + protocol integration

- [ ] Define MCP Module responsibilities and supported protocol roles (client, server, or both) explicitly.
- [ ] Define how MCP tools/resources/prompts are represented and mapped into PRIDE's capability and authorization model.
- [ ] Implement protocol transport/session lifecycle and remote peer trust boundaries.
- [ ] Ensure MCP-originated operations pass through Core policy/authorization; protocol discovery must never grant authority.
- [ ] Add conformance tests for protocol compatibility, tool invocation, failures, cancellation, and trust enforcement.

#### 1D. Plugin Module — parallel security/runtime workstream

- [ ] Complete remaining M3 lifecycle/Host composition and runtime reattachment evidence.
- [ ] Complete M4 Bootstrap Protocol and adversarial end-to-end lifecycle evidence.
- [ ] Complete M5 OS-enforced containment, Linux installer integration, and real systemd/cgroup v2 smoke/E2E verification.
- [ ] Implement and verify Windows containment using Job Objects.
- [ ] Establish macOS native containment feasibility and implementation evidence.
- [ ] Complete M6 Host/runtime composition, SDK integration, and cross-platform conformance.
- [ ] Keep activation fail-closed until authorization, containment, and lifecycle evidence pass.

**Phase 1 exit criteria:** AI, Memory, and MCP expose documented, tested contracts with usable foundational implementations. Plugin runtime security work has explicit platform-specific evidence and does not rely on assumptions from another OS.

### Phase 2 — Core Module foundation

**Blocked by:** Stable minimum AI, Memory, MCP, and Plugin integration contracts. Core may be designed in parallel, but production integration must not depend on undocumented internals.

- [ ] Create Core as an independent Go module after repository/module topology review.
- [ ] Define Core domain contracts and dependency ports.
- [ ] Implement Task Tree and workflow state foundations.
- [ ] Implement Execution Plan model and validation.
- [ ] Define capability identity, discovery, and invocation contracts.
- [ ] Implement policy and authorization boundaries.
- [ ] Add persistence boundaries without coupling Core to a specific Module database.
- [ ] Add unit, contract, and conformance tests in the same PR as each feature.

**Rules:**
- Core must not import private implementation packages from AI, Memory, MCP, or Plugin Modules.
- Core must not own provider credentials, provider API clients, Memory storage, MCP transport internals, or Plugin process internals.
- Core orchestrates through public SDK/Module contracts and platform ports.
- AI assistance is a dependency invoked through AI Capability/SDK contracts, not a hidden provider call from Core.

**Exit criteria:** Core can model and govern a workflow with deterministic state transitions and dependency ports, without requiring the Host or a particular provider implementation.

### Phase 3 — Core workflow and orchestration

- [ ] Implement Context Builder, combining only authorized and relevant context from Memory and execution inputs.
- [ ] Implement Planning boundary and plan validation.
- [ ] Implement Capability Registry and capability resolution.
- [ ] Implement Permission Manager and authorization decisions.
- [ ] Implement Executor and task dispatch.
- [ ] Integrate AI, Memory, MCP, and Plugin capabilities through their public contracts.
- [ ] Add workflow-level integration tests, failure recovery, cancellation, and audit trace coverage.

**Exit criteria:** A complete workflow can be planned, authorized, executed, observed, and recovered without bypassing Module ownership or security policy.

### Phase 4 — Canonical Host composition

**Blocked by:** Core workflow foundation and minimum Module lifecycle/SDK contracts.

- [ ] Define Host composition root and configuration loading.
- [ ] Implement Host-owned workload identity issuance, process authentication, registration, and credential lifecycle using the accepted identity contract and deployment-profile design.
- [ ] Register and initialize Modules through explicit contracts.
- [ ] Define startup ordering, readiness, health, graceful shutdown, and recovery.
- [ ] Bind Core policy/authorization to Module and Plugin execution boundaries.
- [ ] Supervise trusted helper processes where required, with narrow authenticated IPC.
- [ ] Define deployment profiles (for example Linux systemd service and desktop) as profiles of the same Host, not separate Host implementations.
- [ ] Add Host-level integration tests using real Module boundaries.
- [ ] Provide a reproducible development and production bootstrap path.

**Exit criteria:** One canonical Host can start, validate, compose, supervise, and stop the platform deterministically. Plugin activation remains fail-closed if its security prerequisites are not met.

### Phase 5 — Interfaces

- [ ] Implement a terminal/basic interface for first-run setup, status, configuration, and essential workflow interaction.
- [ ] Keep the interface as a Host client/adapter; it must not become a second orchestration root.
- [ ] Implement richer visual UI as a replaceable interface.
- [ ] Add API/CLI interfaces where there is a concrete consumer and security model.
- [ ] Ensure interface replacement or disablement does not change Core or Module domain behavior.

**Exit criteria:** Multiple interfaces can operate against the same Host state and contracts without duplicating platform authority.

### Phase 6 — Platform hardening and release readiness

- [ ] Security review of trust roots, secrets, authorization, IPC, transport, storage, and update paths.
- [ ] Cross-platform conformance suite and explicit support matrix.
- [ ] Backup/restore, upgrade, rollback, and recovery verification.
- [ ] Observability: structured logs, traces, health, diagnostics, and redaction.
- [ ] Performance/resource budgets for local runtimes and concurrent Modules.
- [ ] Packaging, installer, signing, and reproducible release pipeline.
- [ ] End-to-end acceptance tests for fresh install, first run, normal operation, failure, recovery, and uninstall.
- [ ] Publish supported platform/runtime matrix and known limitations.

**Exit criteria:** Release claims are supported by repeatable automated and manual evidence for each declared deployment profile.

---

## 4. Parallel workstreams

These streams can progress while respecting the dependency gates above.

| Workstream | Can proceed in parallel with | Must not bypass |
|---|---|---|
| Plugin security/runtime | AI, Memory, MCP, Core specification work | Core authorization, Host lifecycle, OS containment, fail-closed policy |
| AI provider implementations | Memory foundation, Plugin work, MCP design | Canonical AI SDK contract and AI Module configuration/credential ownership |
| Memory specification and SDK | AI provider work, Plugin work | Core context ownership and privacy/retention decisions |
| MCP protocol research and Module design | AI and Memory foundations | Core authorization and capability governance |
| Core domain design/specification | Module foundation work | Do not ship Core integration against missing or private Module APIs |
| Host architecture/specification | Core and Module work | Do not create a placeholder production Host before composition dependencies are real |
| Interface design | Module and Core work | Do not encode business logic or authority inside UI |

---

## 5. Project-wide engineering rules

1. **Feature-complete PRs:** Each feature PR includes implementation, tests, documentation, and CI/conformance changes appropriate to its scope.
2. **Evidence-based status:** Mark work done only after merged code and relevant tests or operational evidence are verified.
3. **No mock-to-production leap:** Mock/fake tests prove contract behavior, not external provider/runtime operation.
4. **No premature integration:** A consumer must not depend on undocumented private implementation packages from another Module.
5. **Fail closed:** Missing trust, authorization, containment, or configuration evidence must not silently enable execution.
6. **One owner per domain:** Core orchestrates; Modules own their domain; SDKs own communication contracts; Host owns composition/lifecycle; Interfaces present interaction.
7. **No hidden fallback:** Provider/runtime fallback or automatic configuration switching must be explicit, user-governed, and contractually defined.
8. **Cross-platform claims require cross-platform evidence:** Linux tests do not prove Windows or macOS support.
9. **Preserve user control:** Provider choice, configuration selection, permissions, and consequential actions remain governed by explicit platform policy and user intent.
10. **Update the roadmap in the same PR** when milestone scope, dependencies, or status materially changes.

## 6. Immediate next actions

1. Complete shared AI provider conformance: reusable Generation v1 fixtures, equivalent validation/output/metadata/error semantics, cancellation, and lifecycle coverage across Gemini, Ollama, and OpenAI.
2. Run live Gemini SDK → Module acceptance when a valid test credential is available; keep live OpenAI acceptance opt-in because it may incur charges.
3. Define and implement Memory Module + Memory SDK foundations before Core production implementation.
4. Establish the independent MCP Module boundary and protocol integration.
5. Continue Plugin Module M3–M6 integration and platform-specific containment as a parallel security/runtime workstream.
6. Implement Host workload identity runtime and process authentication during Phase 4 Host composition, using the accepted provisioning contract and Linux process-authentication design.

**Current critical-path decision:** Complete foundational Modules and SDK contracts before Core production implementation. Host identity issuance and process authentication are Host-phase responsibilities; their designs do not create a Host runtime or supersede the AI-first dependency sequence.
