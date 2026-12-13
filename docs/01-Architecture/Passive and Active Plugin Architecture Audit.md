# Passive and Active Plugin Architecture — Repository Audit

**Audit date:** 2026-12-13  
**Repository baseline:** `main` after PR #303 merge  
**Scope:** Architecture, Plugin Module, Plugin SDK, relevant schemas, contracts, and roadmap  
**Purpose:** Assess the existing repository against the proposed Passive/Active Plugin model in ADR-019  
**Implementation impact:** Documentation and planning only; no code changes are authorized by this audit

---

## 1. Executive summary

The repository already has substantial Plugin platform foundations: stable Plugin identity, typed Active/Passive metadata, signed capability declarations, dependency evaluation, installation and recovery, lifecycle persistence, runtime process/IPC primitives, and OS-specific containment work.

However, the repository does **not** currently implement the proposed distinction between:
- Passive Plugins as workflow preparation, planning, optimization, and advisory components; and
- Active Plugins as operational capabilities that perform authorized work.

The existing interface-related meaning of "Passive Plugin" is valid and must be preserved: ADR-013 D4 permits a Passive Plugin to replace the built-in Official Interface. The built-in Official Interface itself (currently Terminal) is not a Plugin. The gap is that the SDK's interface-centric description does not yet cover the broader Passive responsibilities proposed here, including Agentic planning, optimization, and evaluation.

The correct conclusion is not that the Plugin Module is missing all necessary foundations. Rather:
- Plugin identity, capability metadata, discovery, lifecycle, and runtime boundaries provide reusable foundations.
- The broader Passive responsibilities, preparation contract, Core plan acceptance flow, role-aware SDK behavior, and compatibility migration are not yet established. The existing Passive interface-provider responsibility remains part of the intended model.
- The current roadmap remains authoritative. This audit does not justify starting implementation early.

**Overall assessment:** Architecture foundations are reusable; Passive/Active role semantics and their workflow contracts are not implemented. Documentation reconciliation and explicit decisions must precede any future implementation.

## 2. Audit baseline and evidence

The audit reviewed the following repository sources on `main`:

| Area | Source |
|---|---|
| Platform extensibility | `docs/01-Architecture/ADR/ADR-013 — Unlimited Plugin Extensibility and Composition.md` |
| Host/Core ownership | `docs/01-Architecture/ADR/ADR-015 — Single Host Platform Composition Architecture.md` |
| Plugin Module scope | `Modules/Plugin_Module/README.md` |
| Plugin roadmap | `Modules/Plugin_Module/roadmap.md` |
| Plugin domain model | `Modules/Plugin_Module/domain/plugin.go` |
| Capability contracts | `Modules/Plugin_Module/capability/declaration.go` |
| Dependency evaluation | `Modules/Plugin_Module/docs/Plugin Capability Dependency Evaluation Contract.md` |
| Lifecycle semantics | `Modules/Plugin_Module/docs/Plugin Lifecycle Domain Contract.md` |
| Production composition boundary | `Modules/Plugin_Module/docs/Plugin Module Production Host Integration Contract.md` |
| Manifest schema | `Modules/Plugin_Module/schemas/plugin-manifest.schema.json` |
| SDK public contract | `sdks/DOCS/SDK Spesification/SDK Plugin/PRIDE Plugin SDK Contract.md` |
| SDK wire contract | `sdks/plugin/proto/plugin_sdk.proto` |

This is a repository architecture audit, not a runtime penetration test, full source-code review, or production deployment verification. Findings below are limited to the inspected sources and current roadmap statements.

## 3. Findings by area

### 3.1 Plugin identity and type metadata

**Observed**
- `Modules/Plugin_Module/domain/plugin.go` defines `PluginTypeUnspecified`, `PluginTypeActive`, and `PluginTypePassive`.
- The domain `Plugin` record has one singular `Type PluginType` field.
- The Plugin SDK Protobuf also defines a singular `PluginType` enum with Active and Passive values.
- The SDK PluginRecord and PluginMetadata expose this singular type.
- The developer-owned `plugin-manifest.schema.json` does not declare a PluginType field. Type is not currently a developer-manifest property in that schema.

**Assessment**
- A type marker exists, but it cannot represent the proposed lifecycle, scheduling, or per-capability role semantics.
- The singular field cannot faithfully represent a package whose capabilities include both preparation and operational actions.
- No conclusion should be drawn that multi-role Plugin support exists.
- Since the manifest schema does not currently carry this field, the source and authority for assigning the type must remain explicit in future contract work.

**Gap:** Role semantics, source of truth, per-capability role metadata, and mixed-role package policy are undefined.

### 3.2 Passive Plugin semantics

**Observed**
- ADR-013 D4 uses Passive Plugin in the context of replacing or disabling the Official Interface.
- ADR-013 D5 separately accepts Agentic Plugins for planning, decomposition, delegation, and orchestration.
- ADR-013 D7 says categories are descriptive and non-exhaustive, and a Plugin may provide multiple roles.
- The Plugin SDK Contract section 18 describes Passive Plugins as UI, dashboard, sidebar, theme, settings, and similar extensions, and says they are not executed by the Executor.
- The SDK Contract describes Active Plugins as executable functionality such as filesystem, browser, Git, calculator, Python runtime, and terminal.

**Assessment**
- ADR-013 D4 and the SDK's interface-oriented description establish a valid Passive responsibility: a Plugin may provide, extend, or replace the built-in Official Interface.
- The built-in Official Interface (currently Terminal) is a platform interface, not a Plugin. It must not be classified as a Passive Plugin.
- The SDK description is incomplete relative to the broader proposed Passive responsibilities: planning, optimization, evaluation, and advisory behavior.
- ADR-013 D5 already recognizes Agentic Plugins for planning and orchestration; ADR-019 proposes classifying those responsibilities as Passive.
- The two meanings are compatible when Passive is defined broadly to include both interaction/interface provision and workflow preparation.

**Gap:** Unify and broaden Passive semantics while explicitly distinguishing the built-in Official Interface from a Passive interface-provider Plugin.

### 3.3 Capability declaration and dependency evaluation

**Observed**
- The Plugin Module has a typed, validated capability declaration containing capability ID, name, description, contract version, invocation mode, input/output schema references, platform compatibility, and dependencies.
- The accepted dependency evaluation contract explicitly says the Plugin Module does not select providers, authorize, filter by lifecycle, orchestrate cross-Plugin invocation, or execute composition.
- The Module returns descriptive dependency candidates and potential-cycle diagnostics; Core owns provider selection, composition planning, authorization, and execution ordering.
- Capability declarations and permission IDs are metadata, not grants.

**Assessment**
- This is a strong foundation for both proposed Plugin roles.
- The existing separation prevents the Plugin Module from becoming a second Capability Registry or workflow orchestrator.
- However, the current capability declaration has no explicit Passive/Active role or preparation-vs-action semantic.
- The existing invocation mode is request/response and does not by itself define whether a capability is advisory preparation or a side-effecting action.

**Gap:** Future contracts need a role/operation semantic and explicit side-effect/data-access classification. This must not be added as an authorization shortcut.

### 3.4 Workflow and Core boundary

**Observed**
- ADR-013 defines Core as the platform kernel and stable workflow authority.
- ADR-015 establishes Single Host, Modular Core, Multi-Interface Architecture.
- ADR-015 says Core owns workflow, policy, identity, authorization, capability governance, and cross-domain coordination.
- The Plugin Module dependency evaluation contract leaves provider selection, composition planning, authorization, and execution ordering to Core.
- The SDK contract describes communication and Plugin management boundaries, not a universal planner.

**Assessment**
- The existing ownership model is compatible with the proposed division.
- Passive Plugins should provide plans and advisory results; Core must validate and accept or reject them.
- Active Plugins should perform only the capability selected and authorized by Core.
- Agentic AI must not become a second Core or an authorization authority.

**Gap:** No accepted contract was found defining Passive preparation requests/results, plan validation, plan acceptance, or the handoff from preparation to authorized execution.

### 3.5 Lifecycle and runtime behavior

**Observed**
- Plugin lifecycle separates administrative desired state, runtime intent, and observed runtime state.
- Enable does not imply Start; Disable stops runtime intent.
- Start/Stop are separate operations, with immutable runtime identity and recovery semantics.
- The runtime architecture requires out-of-process workers, authenticated local IPC, bounded protocols, host-owned process supervision, and explicit authorization boundaries.
- The Plugin Module roadmap marks M3 and M4 in progress, M5 in progress, and M6 pending. Full Host composition, cross-platform reattachment verification, containment integration, and end-to-end lifecycle integration remain.
- The production Host integration contract explicitly states that it is a composition contract, not evidence that a production Host exists.

**Assessment**
- The current lifecycle model is intentionally generic and does not establish different scheduling or startup semantics for Passive and Active roles.
- It is not safe to assume Passive Plugins start before every workflow or Active Plugins start only when invoked.
- Persistent and on-demand activation are useful future lifecycle policies, but are orthogonal to role and not established as user-selectable modes in the current implementation.

**Gap:** Role-aware scheduling, pre-workflow activation, runtime readiness policy, and resource budgets are not defined or implemented.

### 3.6 SDK contract and wire protocol

**Observed**
- The Plugin SDK Contract is marked Draft.
- It describes a singular Active/Passive classification and assigns Passive the UI-extension meaning.
- The Protobuf service currently exposes read-only discovery methods: ListPlugins, GetPlugin, FindPluginsByCapability, GetPluginMetadata, and GetPluginState.
- The Protobuf source comment states that lifecycle and execution RPCs are deferred until later protocol increments.
- There are no preparation/plan RPCs or role-specific invocation semantics in the inspected wire contract.

**Assessment**
- The SDK is not yet a complete execution boundary for the proposed two-role workflow.
- The existing type enum should not be treated as a mature, stable contract for the new semantics.
- A schema change now would be premature because the Core preparation contract and mixed-role policy are still undecided.

**Gap:** SDK contract reconciliation and a versioned migration are required after the ADR decisions are accepted and the roadmap reaches the relevant integration work.

### 3.7 Manifest and Marketplace metadata

**Observed**
- The inspected Plugin Manifest schema carries developer-owned identity and descriptive metadata.
- It does not define the new Passive/Active workflow role or a UI-provider role.
- Capability declarations and protected metadata are handled separately from the developer Manifest.
- The Plugin Module roadmap and installation/trust architecture require verified declarations and signed metadata before they enter the trusted catalog.

**Assessment**
- The role should not be inferred from a name, category, description, or arbitrary Marketplace attribute.
- The future role source must be included in a versioned, verified contract.
- The audit did not find sufficient evidence to conclude that Marketplace descriptor schemas already support the new role semantics.

**Gap:** Define the source of truth, signature coverage, schema versioning, and backward compatibility for role declarations.

## 4. Compatibility and terminology conflicts

| Existing concept | Existing meaning | Proposed treatment |
|---|---|---|
| Official Interface in ADR-013 D4 | Built-in interaction interface; Terminal is the current implementation | It is a platform interface, not a Plugin |
| Passive Plugin in ADR-013 D4 / SDK Contract | May provide, extend, or replace the Official Interface; UI extensions are not executed by Executor | Preserve as a core Passive responsibility and clarify its interaction contract |
| Agentic Plugin in ADR-013 D5 | Planning and orchestration extension | Candidate Passive workflow role |
| Active Plugin in SDK Contract | Executable tools and integrations | Align with Active operational role, subject to Core authorization |
| Singular PluginType field | One Active/Passive value | Insufficient for mixed-role capability packages; migration decision required |
| Capability declaration | Versioned capability metadata and dependencies | Reusable foundation; role and side-effect semantics still missing |

The semantic clarification must not silently change the behavior of already installed Plugins. A migration plan must define how existing type values are interpreted and how older SDK consumers behave. In particular, no migration may classify the built-in Terminal Official Interface as a Plugin.

## 5. Reusable foundations

The following foundations should be retained rather than rebuilt:

1. Stable Plugin identity and immutable installed version identity.
2. Signed artifact verification and protected metadata separation.
3. Typed, versioned capability declarations and bounded schema validation.
4. Capability catalog and deterministic discovery.
5. Descriptive dependency evaluation with provider selection delegated to Core.
6. Plugin lifecycle ownership and durable recovery semantics.
7. SDK-neutral RuntimePort boundary.
8. Authenticated, bounded runtime IPC and process supervision foundations.
9. Host-owned OS containment direction.
10. Explicit Core authorization and Host enforcement boundaries.
11. Plugin Module roadmap gates and production Host integration contract.

These foundations are reusable, but their existence does not mean the Passive/Active workflow architecture is implemented.

## 6. Gap register

| ID | Gap | Severity | Required planning outcome |
|---|---|---|---|
| PA-01 | Passive semantics are underspecified across interface provision and workflow preparation | High | Preserve ADR-013 D4 and broaden/reconcile ADR-019 and SDK definitions |
| PA-02 | Built-in Official Interface is not explicitly distinguished from a Passive interface-provider Plugin in the proposed model | High | State that Terminal is the built-in Official Interface, not a Plugin; alternative interface providers are Passive Plugins |
| PA-03 | Singular PluginType cannot express mixed-role capabilities | High | Decide package-level vs capability-level roles and migration |
| PA-04 | No preparation request/result contract | Critical | Define Core-owned plan input, output, validation, and acceptance |
| PA-05 | No explicit side-effect/data-access semantics per capability | High | Define contract metadata; do not treat role as permission |
| PA-06 | No role-aware scheduling/lifecycle policy | High | Define persistent/on-demand policy independently from role |
| PA-07 | No role-specific SDK wire operations | High | Defer protocol evolution until Core contract and roadmap prerequisites |
| PA-08 | Role metadata source/signature/compatibility unclear | High | Define schema ownership and signed descriptor migration |
| PA-09 | No conformance suite for Passive/Active behavior | Medium | Define positive/negative conformance cases before implementation |
| PA-10 | Plugin Host/runtime integration remains incomplete | Critical | Continue existing M3–M6 roadmap; do not treat role ADR as a shortcut |

Severity indicates architectural impact, not a claim that the existing Plugin Module is broken.

## 7. Recommendations

### Planning sequence

1. Review and accept or revise ADR-019.
2. Reconcile ADR-013 and the Plugin SDK Contract terminology without changing implementation.
3. Decide whether roles belong to each capability, each Plugin package, or both.
4. Decide how a single package exposing preparation and operational capabilities is represented.
5. Define the Core-owned preparation/plan acceptance contract.
6. Define side-effect, data classification, resource, and confirmation metadata independently from role.
7. Define migration and compatibility for existing PluginType values and installed records.
8. Only when the roadmap reaches the relevant Plugin/Core/SDK integration milestones, implement schema, SDK, lifecycle, runtime, and conformance changes as separate cohesive work.

### Explicitly deferred

- No code or schema changes.
- No Plugin SDK Protobuf changes.
- No Plugin Module lifecycle or runtime changes.
- No new execution pipeline.
- No Agentic AI or optimizer implementation.
- No roadmap milestone advancement.
- No claim of production readiness.

## 8. Audit conclusion

The proposed Passive/Active model is compatible with PRIDE's existing Core/Host ownership principles, but it is not a feature that can be added safely by changing the existing enum alone.

The most important design issue is semantic precision: Passive must cover both interface provision (including governed replacement of the built-in Official Interface) and workflow preparation/optimization. The built-in Official Interface—currently Terminal—is not a Plugin. A third-party or separately installed interface replacement is a Passive Plugin. This distinction preserves ADR-013 D4 rather than treating interface provision as orthogonal to Passive.

The strongest existing foundation is the capability-oriented architecture: Plugin Module validates and discovers declarations; Core selects and authorizes; Host enforces runtime boundaries; Plugin SDK carries communication. The new model should be layered onto that foundation rather than moving planning or authorization into Plugin Module.

**Final audit status:** Completed for architecture/documentation review. Implementation status remains unchanged and follows the existing Plugin Module roadmap.
