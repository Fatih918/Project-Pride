# ADR-019 — Passive and Active Plugin Roles

**Status:** Proposed  
**Date:** 2026-12-13  
**Category:** Platform Architecture  
**Decision ID:** ADR-019  
**Decision owner:** PRIDE project owner  
**Depends on:** ADR-002, ADR-004, ADR-009, ADR-010, ADR-011, ADR-013, ADR-015; Plugin SDK Contract; Plugin Module lifecycle and runtime contracts

---

## 1. Context

PRIDE intends to support an open-ended Plugin ecosystem. The existing architecture establishes Plugin identity, capability declarations, discovery, installation, lifecycle, dependency evaluation, SDK boundaries, and an isolated runtime direction. However, the current use of Plugin categories does not yet provide a sufficiently precise distinction between Plugins that prepare or optimize a workflow and Plugins that perform the requested work.

This distinction matters because these two responsibilities have different authority, side-effect, scheduling, and security requirements.

Examples of preparation and optimization responsibilities include:

- Agentic planning, task decomposition, and plan revision.
- AI request and context optimization to reduce unnecessary model/API usage.
- Local compute and resource optimization for constrained devices.
- Model or provider suitability recommendations.
- Cache and context preparation.

Examples of execution responsibilities include:

- Window and application control.
- Browser navigation and interaction.
- OCR extraction.
- File operations.
- Video editing and other concrete transformations.
- Other bounded actions that change or inspect external state.

The current repository also uses the term **Passive Plugin** for some interface-related behavior. ADR-013 D4 permits a Passive Plugin to replace the Official Interface, and the current Plugin SDK Contract describes Passive Plugins primarily as interface extensions that are not executed by the Executor. That meaning is not identical to the preparation/optimization meaning proposed here.

Without an explicit decision, the same label could describe unrelated responsibilities, and Plugin type metadata could be mistaken for execution policy or authorization.

## 2. Decision proposal

PRIDE should classify Plugin responsibilities using two primary roles:

1. **Passive Plugin** — provides preparation, planning, optimization, evaluation, and advisory behavior that helps determine how a workflow should be performed.
2. **Active Plugin** — provides operational capabilities that perform bounded work or interact with external state on behalf of an authorized workflow.

These roles describe the responsibility of a Plugin capability in the platform workflow. They do not imply that a Plugin is trusted, authorized, always running, or entitled to invoke another Plugin.

The two roles are the primary workflow taxonomy, not a closed list of all possible Plugin capabilities. A Plugin package may eventually expose multiple capabilities with different roles, subject to explicit manifest and SDK contract support. Until that contract is designed and implemented, consumers must not infer multi-role support from the existing singular PluginType field.

### 2.1 Passive Plugin

A Passive Plugin contributes intelligence or preparation to a workflow. Its outputs may influence a plan, execution parameters, resource profile, provider choice, context selection, or evaluation recommendation.

Examples:

| Example | Responsibility |
|---|---|
| Agentic AI | Propose a task plan, decomposition, and revisions |
| Token Optimizer | Propose context reduction, request shaping, or model-call minimization |
| Compute Optimizer | Recommend CPU/RAM-aware execution profiles |
| Model Selector | Recommend a model/provider suitable for a task and device |
| Context Optimizer | Prepare relevant, bounded context |
| Cache Advisor | Identify reusable results or cache opportunities |

Passive Plugins may be invoked before workflow execution and, where useful, during workflow observation or replanning. The word "Passive" does not mean that a Plugin must be permanently running or that it cannot perform computation.

A Passive Plugin must not independently:
- Authorize a workflow or capability invocation.
- Override Core policy, user consent, or permission decisions.
- Directly execute an Active Plugin capability outside Core-controlled invocation.
- Grant itself access to credentials, private data, host resources, or another Plugin.
- Convert an advisory output into an executed side effect without Core validation and authorization.

A Passive Plugin returns proposals, plans, assessments, or bounded transformations. Core remains responsible for validating whether those outputs are applicable and may be used.

### 2.2 Active Plugin

An Active Plugin provides an operational capability that performs a bounded action or obtains data from an external or host-controlled system.

Examples:

| Example | Responsibility |
|---|---|
| Window Controller | Interact with authorized windows or applications |
| Browser Automation | Navigate, inspect, and interact with browser sessions |
| OCR Engine | Extract text from supplied image or screen content |
| Video Editor | Transform media according to an authorized operation |
| File Tool | Read, write, move, or transform permitted files |
| Terminal Tool | Execute explicitly authorized commands within its runtime boundary |

Active Plugin invocation is always subject to capability compatibility, caller identity, Core authorization, user confirmation policy, runtime readiness, and Host-enforced isolation.

Active does not mean unrestricted, privileged, or automatically approved.

### 2.3 UI and interface replacement are orthogonal

The ability to provide, extend, replace, or disable an interface is an **interface-provider role/capability**, not the defining meaning of Passive Plugin in this proposal.

ADR-013 D4 remains an architectural requirement: compliant Plugins may replace eligible non-kernel interface implementations through a governed mechanism, with a trusted recovery and administration path preserved.

The UI replacement role must be represented explicitly in a future contract. It must not be silently inferred from the Passive role, and it must not be lost when the Passive role is redefined around workflow preparation.

## 3. Workflow relationship

The proposed logical relationship is:

```text
User Request
    |
    v
PRIDE Core — request intake and policy context
    |
    v
Passive Plugin phase
    |  plans, optimizes, evaluates, recommends
    v
PRIDE Core — validates plan, policy, permissions,
    |         capability availability and confirmation
    v
Active Plugin phase
    |  performs authorized operations
    v
PRIDE Core — evaluates results and completion
    |
    +----> Passive Plugin phase (optional reassessment)
    |
    v
User-facing result
```

This is a conceptual flow, not a requirement that every workflow invoke both roles. Core may skip Passive Plugins when no preparation is needed. A workflow may invoke several Passive Plugins, one or more Active Plugins, or repeat a preparation/execution cycle when results require replanning.

Plugins communicate through the supported Plugin SDK and platform contracts. Passive and Active Plugins do not gain direct peer access or shared-memory access merely because they participate in the same workflow.

## 4. Normative boundaries proposed

### D1 — Core remains the workflow authority

Core owns workflow state, plan acceptance, execution ordering, capability resolution, authorization, confirmation policy, and completion decisions.

A Passive Plugin may propose a plan. It does not own the canonical workflow or make the final authorization decision.

An Active Plugin may perform an authorized capability. It does not decide whether the overall workflow is permitted or complete.

### D2 — Capability role is descriptive metadata, not authority

The Passive or Active role classifies the responsibility of a capability. It is not a permission, trust level, runtime privilege, or authorization grant.

Permission declarations and signed metadata remain inputs to platform policy. Core makes authorization decisions, and Host/runtime boundaries enforce the resulting grants.

### D3 — Capability contracts remain the invocation boundary

Core consumes versioned capability declarations and selects providers. Plugin Module owns Plugin-specific declaration validation, cataloging, and descriptive dependency evaluation. Plugin SDK provides the communication boundary. Host owns process and OS isolation.

No Plugin may bypass these boundaries through direct calls, internal database access, shared memory, or ambient credentials.

### D4 — Passive output is untrusted input

Plans, optimization results, model recommendations, resource recommendations, and other Passive outputs are untrusted Plugin output.

Core must validate:
- Schema and contract version.
- Referenced capabilities and provider availability.
- Workflow constraints and user intent.
- Authorization and confirmation requirements.
- Resource limits and policy constraints.
- Any transformations that affect user data, credentials, or external requests.

A valid schema does not make a recommendation safe or authorized.

### D5 — Active operations require explicit authorization

Every Active capability invocation must be checked against the current principal, workflow context, capability contract, policy, and applicable user confirmation requirements. Authorization is evaluated per invocation and is not inherited from a dependency or prior successful operation unless a separately defined policy explicitly permits it.

### D6 — Lifecycle is orthogonal to Plugin role

Passive/Active classification does not define whether a Plugin is persistent or on-demand.

A future lifecycle contract may support modes such as:
- **Persistent:** Host keeps the Plugin runtime available within its configured lifecycle.
- **On-demand:** Host activates the Plugin only when an eligible operation requires it.

These modes are independent of Passive/Active responsibility. They are proposed vocabulary only; this ADR does not assert that the current runtime supports them as selectable policies.

### D7 — Plugin roles are not inferred from examples

A Plugin's role must be declared through a versioned, validated contract. Names, descriptions, Marketplace categories, package names, and developer claims must not be used as execution authority.

A Plugin may contain multiple capability declarations. Whether a single Plugin can declare both Passive and Active roles requires an explicit future schema and lifecycle decision. The existing singular PluginType field is not sufficient evidence of such support.

### D8 — Replaceability remains governed

Passive and Active implementations should be replaceable where their public contracts permit it. Provider selection, priority, conflict resolution, fallback, and migration remain Core/platform decisions under explicit policy.

Replacing a provider must not change capability identity or weaken authorization and isolation requirements.

## 5. Terminology reconciliation

This proposal changes the intended meaning of **Passive Plugin** from the older interface-centric usage to workflow preparation and optimization.

The following existing decisions remain valid:
- ADR-013's open-ended Plugin ecosystem and non-exhaustive categories.
- ADR-013's ability to replace the Official Interface through a governed mechanism.
- ADR-013's Agentic Plugin extensibility.
- ADR-015's single Host, modular Core, and multi-interface architecture.
- Core authorization and Host enforcement boundaries.
- Plugin Module ownership of Plugin registry, discovery, installation, and lifecycle invariants.

The following documents require reconciliation after this ADR is accepted:
1. ADR-013 D4 and D7 references to Passive Plugin.
2. Plugin SDK Contract sections describing Active and Passive Plugin semantics.
3. Plugin SDK Protobuf `PluginType` and Plugin metadata representation.
4. Plugin Module domain `PluginType`, persistence, validation, and lifecycle compatibility.
5. Marketplace and registry descriptor schemas and developer documentation.
6. Plugin Module roadmap and conformance fixtures.

The reconciliation must preserve interface replacement as an independent capability/role and must not silently reinterpret existing installed Plugin records.

## 6. Security and failure considerations

- Passive Plugins may receive sensitive task context only through explicitly authorized, data-minimized contracts.
- Agentic planning does not imply permission to invoke tools.
- Optimizers must not silently remove user constraints, alter destinations, or change requested outcomes.
- Compute recommendations are advisory; Host enforces actual resource limits.
- Active Plugins run within the applicable isolated runtime and receive only scoped brokered capabilities.
- Failure, timeout, malformed output, or unavailable Passive Plugin must not cause Core to bypass policy or silently use an unsafe fallback.
- Failure of an Active Plugin must be surfaced as an execution outcome; retry behavior must respect idempotency and side-effect uncertainty.
- The platform must preserve a trusted administration and recovery path even when interface-provider Plugins are selected.

## 7. Consequences

### Positive

- Separates workflow intelligence and optimization from operational execution.
- Gives Agentic AI a clear extension point without making it a second Core.
- Enables device-aware optimization for local-first and low-resource environments.
- Makes capability permissions and side effects easier to reason about.
- Preserves extensibility for future Plugin capabilities and implementations.

### Costs and risks

- Existing uses of Passive Plugin have conflicting semantics and require migration planning.
- Plugin metadata and SDK contracts may need a versioned evolution.
- Core needs explicit contracts for accepting plans and advisory outputs.
- Lifecycle, scheduling, and runtime policy must not be inferred from the new role labels.
- Mixed-role Plugins require careful identity, lifecycle, and permission modeling.

## 8. Explicit non-goals

This ADR does not:
- Implement Passive or Active execution pipelines.
- Add or change Plugin SDK RPCs or Protobuf fields.
- Change Plugin Module domain models, persistence, lifecycle, or runtime behavior.
- Implement an Agentic AI framework or optimizer.
- Grant Plugins new permissions or host access.
- Define a universal workflow planner.
- Define concrete scheduling, retry, priority, or fallback algorithms.
- Declare the Plugin Module production-ready.
- Change the current implementation roadmap or authorize implementation work.

## 9. Acceptance criteria for this decision

Before this proposal is marked Accepted:
1. The project owner confirms the proposed meaning of Passive and Active.
2. The interface-provider role is explicitly accepted as orthogonal to Passive/Active.
3. The policy for a Plugin package exposing both roles is decided.
4. The SDK and manifest migration strategy is agreed, including compatibility for existing Plugin records.
5. The proposal is reconciled with ADR-013 and ADR-015 without changing their ownership boundaries.

## 10. Implementation sequencing

Implementation is intentionally deferred.

When the roadmap reaches Plugin architecture reconciliation, work should proceed only after the relevant Core and Host contracts are ready. The future implementation plan must separately specify:
1. Versioned Plugin role/capability metadata.
2. SDK request/response contracts for preparation and action capabilities.
3. Core plan-validation and authorization flow.
4. Host lifecycle, runtime scheduling, and isolation requirements.
5. Migration and compatibility behavior for existing Plugin records.
6. Conformance tests and end-to-end security tests.

No implementation milestone is created or advanced by this ADR proposal.
