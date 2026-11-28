# Plugin Capability Dependency Evaluation Contract

**Contract ID:** PDEC-0001  
**Version:** 1.1.0  
**Status:** Accepted implementation contract  
**Owner:** PRIDE Plugin Module  
**Consumers:** PRIDE Core Capability Registry and diagnostics  
**Related:** PLR-ADR-0004, POCS-0001, ADR-004, ADR-013

---

## 1. Purpose

This contract defines the bounded, descriptive dependency evaluation supplied by the Plugin Module. It lets Core inspect the declared dependency graph of installed Plugin releases before Core performs platform-level provider selection and composition planning.

The evaluator is not a second Capability Registry. It does not decide which provider will execute.

## 2. Input

The discovery application operation is:

`Service.EvaluateCapabilityDependencies(ctx, CapabilityDependencyQuery)`

The query contains `RootPluginIDs`, one to 64 distinct installed Plugin IDs. Root identifiers are sorted before traversal so caller ordering does not affect the result.

Every root must contain at least one versioned capability contract. Legacy declarations containing only `id`, `name`, and `description` are not sufficient input to this operation.

The operation reads the installed Plugin repository exactly once and uses that returned snapshot for root lookup and every transitive candidate query. The repository snapshot is the consistency boundary for one evaluation; no later repository reads are permitted during that operation.

The operation uses the verified, persisted `domain.ProtectedMetadata.CapabilityContracts` and validates those declarations again before graph evaluation. It does not accept caller-supplied schema references or arbitrary dependency metadata.

## 3. Discovery semantics

1. Every capability declaration belonging to each root Plugin is included as a graph node.
2. For every dependency, the discovery service queries the existing versioned Capability Catalog by exact capability ID and version requirement.
3. All matching declarations are included. The evaluator MUST NOT select a single candidate.
4. Candidate pagination is exhausted against the same captured repository snapshot using the catalog's deterministic snapshot token. No independent repository read occurs for later dependency queries. A pagination-token error or repository snapshot-read error fails the whole operation; partial results are not returned.
5. Each discovered candidate's dependencies are traversed recursively.
6. Repeated immutable declaration nodes are included once. Node identity is the tuple `(PluginID, capability ID, contract version)`.
7. Disabled and unavailable Plugins remain visible as descriptive candidates. Lifecycle eligibility is evaluated by Core, not this operation.
8. The graph is bounded to 256 unique declaration nodes. A graph exceeding this bound is rejected with `capability.ErrDependencyGraphTooLarge`.
9. The query is bounded to 64 root Plugins. Context cancellation is propagated.

The catalog searches Plugin declarations only. It is not a query against Core's complete platform Capability Registry.

## 4. Result model

The operation returns `capability.DependencyEvaluation`.

### 4.1 Nodes

Each `DependencyNodeResult` identifies one declaration by:

- `PluginID`
- `CapabilityID`
- `ContractVersion`

Its `Dependencies` contains one `DependencyResult` per declared dependency, preserving the declaration's order.

Each dependency result contains:

- `CapabilityID`: required capability identifier.
- `VersionRequirement`: original validated SemVer requirement.
- `Kind`: `required` or `optional`.
- `Status`: `resolved`, `missing_required`, `missing_optional`, or `platform_owned`.
- `MatchingProviders`: every Plugin declaration whose contract version satisfies the requirement; empty for `platform_owned` dependencies.

A matching provider is descriptive evidence only. It is not an execution target, authorization grant, lifecycle guarantee, or selected provider.

### 4.2 Status semantics

| Status | Meaning |
|---|---|
| `resolved` | At least one compatible Plugin declaration was found |
| `missing_required` | No compatible Plugin declaration was found for a required dependency |
| `missing_optional` | No compatible Plugin declaration was found for an optional dependency |
| `platform_owned` | The dependency uses the reserved `io.pride/*` namespace and is delegated to Core's complete Capability Registry |

`platform_owned` is neither resolved nor missing: the Plugin Module deliberately does not query its Plugin-only catalog for Core-owned declarations. Core MUST resolve the dependency against its complete platform Capability Registry and report its own resolution outcome.

`resolved` does not mean that the dependency is executable. Core must still evaluate platform support, trust, lifecycle, runtime compatibility, provider policy, and authorization.

### 4.3 Potential cycles

`PotentialCycles` reports strongly connected components in the required-dependency graph.

The graph contains an edge from a declaration to every matching candidate for each required dependency. When multiple candidates exist, a reported cycle is therefore potential: Core may choose a different candidate and produce an acyclic composition.

Optional dependency edges do not contribute to cycle detection. A self-edge is reported as a cycle.

A cycle is diagnostic data, not an authorization or provider-selection decision. The evaluator does not reject the graph merely because a potential cycle exists.

## 5. Determinism

For the same repository snapshot and query, the evaluator returns the same result ordering. One evaluation MUST use exactly one repository snapshot for roots and all recursively discovered candidates:

- root Plugin IDs are sorted;
- catalog candidates use the catalog's deterministic Plugin ordering;
- graph nodes are sorted by Plugin ID, capability ID, and contract version;
- matching providers and cycle members are sorted by the same identity tuple;
- cycle components are sorted by their first member.

Dependency entries preserve declaration order. Consumers MUST NOT depend on repository insertion order.

## 6. Errors and fail-closed behavior

The operation returns an error and no partial evaluation when:

- the root list is empty, too large, blank, or contains duplicate IDs;
- a root Plugin does not exist or has no versioned capability contracts;
- persisted declaration metadata is malformed or duplicated;
- the catalog query or page token is invalid/stale;
- the graph exceeds 256 nodes;
- the context is cancelled or a repository operation fails.

The evaluator does not silently truncate candidates or dependencies.

## 7. Ownership boundary

| Concern | Owner |
|---|---|
| Verified declaration storage and Plugin candidate discovery | Plugin Module |
| Descriptive dependency graph evaluation and potential-cycle diagnostics | Plugin Module |
| Complete platform capability registry, including Core-owned capabilities | Core |
| Lifecycle eligibility and runtime availability | Core / Runtime Host |
| Final provider selection and composition plan | Core |
| Per-invocation authorization | Core Authorization |
| Execution and resource enforcement | Runtime Host |

The Plugin Module MUST NOT perform provider ranking/selection, lifecycle filtering, authorization, cross-Plugin invocation, execution ordering, or composition execution.

The output is an internal SDK-neutral application contract. It is not a gRPC/Protobuf wire contract. Any future remote API MUST introduce an explicitly versioned protocol mapping rather than exposing Go implementation types directly.

## 8. Non-goals

PDEC-0001 does not define:

- complete cross-Plugin composition or execution plans;
- provider ranking, conflict resolution, or fallback;
- Core-owned capability matching; the `platform_owned` status only marks the ownership hand-off and does not perform that matching;
- authorization or permission inheritance;
- runtime loading, invocation, retries, or failure recovery;
- automatic installation of missing dependencies;
- Marketplace namespace ownership or trust verification.

## 9. Conformance

The conformance suite MUST verify required and optional missing states, Core-owned dependency delegation, compatible version matching, multiple candidate preservation, deterministic output, required-cycle diagnostics, and exclusion of optional-only cycles from cycle detection.

Run from the Plugin Module:

```sh
go test ./conformance/open-capability/v1
```
