# ADR-021 — Host-Mediated AI Module Management Control Plane

**Status:** Proposed  
**Date:** 2026-12-16  
**Category:** Platform Security / AI Module Architecture  
**Decision ID:** ADR-021  
**Related:** ADR-015, ADR-016, ADR-017, ADR-018, ADR-020; AI Module M2.7

---

## 1. Context

The AI Module exposes a workload-facing pride.ai.v1.AIService.Execute API and a private Host-to-Module credential lifecycle API. Configuration and credential management services exist inside the Module, but there is no authenticated management RPC.

Adding configuration and credential mutations directly to the workload-facing AI SDK would mix inference execution with administrative authority. Exposing those operations directly to a UI would make the UI an authorization boundary and bypass the canonical Host.

The management surface must preserve the existing ownership split:
- Host owns platform identity, administrative authorization, and credential lifecycle authority.
- AI Module owns AI configuration state and encrypted credential payload persistence.
- Provider implementations consume resolved credentials only through the existing execution path.

## 2. Decision proposal

PRIDE SHALL expose AI Module management operations through a private Host-to-AI-Module management control plane.

The canonical Host is the only external management gateway. User interfaces, terminal clients, SDK consumers, and plugins MUST submit management requests to Host; they MUST NOT call the AI Module management RPC directly.

The management service MUST be a separate protobuf service and package from the workload-facing AIService.Execute contract. Management methods MUST NOT be added to AIService.

## 3. Authentication and authorization

The management service MUST be registered only on the dedicated AI Module control-plane listener protected by mutual TLS and an exact allow-list of the canonical Host SPIFFE identity.

- The transport authenticates the Host process identity.
- Host authenticates and authorizes the initiating user/operator before forwarding a management request.
- AI Module trusts only the authenticated Host service identity. It MUST NOT treat caller-supplied user IDs, roles, permissions, or metadata as proof of authorization.
- The management RPC MUST fail closed when mTLS credentials or the expected Host identity are unavailable.
- The management service MUST NOT be registered on the workload-facing SDK listener or a plaintext listener.

The existing dedicated Host credential lifecycle listener is the preferred transport boundary to extend, provided the service remains separately registered and its message-size, method, and authorization constraints are explicit. A second listener requires a separate security justification.

## 4. Ownership and operation semantics

AI Module remains authoritative for its configuration records, selected-configuration state, encrypted payload rows, and configuration-to-credential referential integrity.

Host remains authoritative for credential reference issuance, ownership, activation, revocation, KEK custody, and administrative authorization.

Management methods may request configuration and credential operations, but they MUST delegate credential creation, rotation, and revocation to the Host-backed provisioning interfaces in production composition. The Module MUST NOT create Host ownership records independently or fall back to a legacy credential store when Host-backed mode is selected.

A configuration deletion MUST NOT revoke a credential merely because one configuration was deleted. Shared credential references remain protected by Module referential-integrity checks. Credential deletion is rejected while any configuration references the credential.

Configuration mutation semantics MUST preserve compare-and-swap behavior where a caller supplies an expected revision or prior credential reference. A successful persistence mutation and provider-cache invalidation are distinct outcomes; failures MUST be surfaced without deleting a credential that the persisted configuration now references.

## 5. Secret handling

Secret-bearing management requests MUST be transported only over the authenticated mTLS control plane.

The implementation MUST:
- avoid logging request bodies, provider secrets, provisioning handles, DEKs, KEKs, or wrapped DEKs;
- avoid placing secret material in gRPC metadata, error details, audit events, or support bundles;
- clear transient secret buffers when ownership has safely transferred;
- use Host-backed provisioning and the Module-owned encrypted payload store;
- return opaque credential references and non-secret lifecycle/configuration metadata only.

Management responses MUST NOT expose credential plaintext, ciphertext, DEKs, KEKs, provisioning handles, or internal ownership-ledger records.

## 6. Delivery milestones

Implementation is deliberately incremental:

1. **M2.7.1 — Trust boundary and contract:** separate management protobuf contract, dedicated mTLS registration, exact Host identity tests, and negative tests for unauthenticated or wrong-identity callers.
2. **M2.7.2 — Read-only management:** list/get configuration and safe credential-reference metadata.
3. **M2.7.3 — Create/select:** validated configuration creation and selection, with Host-backed credential provisioning.
4. **M2.7.4 — Update/delete:** explicit update semantics, selected-configuration behavior, and cache invalidation.
5. **M2.7.5 — Credential rotate/delete:** Host-backed rotation, shared-reference protection, and cleanup behavior.
6. **M2.7.6 — Cross-process consistency:** serialized/revisioned mutations, cache invalidation coordination, and restart behavior.
7. **M2.7.7 — Lifecycle acceptance:** authenticated cross-process acceptance from Host request through persistence, resolution, and provider execution.

Each milestone requires tests and evidence before its roadmap item is marked complete. This ADR does not imply that the full Host composition or user-facing management UI is implemented.

## 7. Consequences

### Positive
- Administrative authority remains centralized in Host.
- Workload inference and platform management remain separate contracts.
- AI Module retains ownership of its domain data and encrypted payload persistence.
- UI and SDK clients cannot bypass Host authorization by calling Module management methods directly.
- Management operations can be implemented incrementally without implementing the full Host runtime.

### Costs and limitations
- Host must provide an authenticated management gateway and forward authorized requests.
- The Module needs a dedicated private management service and production composition.
- Cross-process cache consistency and crash recovery remain explicit engineering requirements; mTLS alone does not solve them.
- A Host-authenticated RPC proves the calling Host identity, not the initiating human identity. Host authorization and audit are therefore mandatory.

## 8. Non-goals

This ADR does not:
- add management methods to AIService.Execute;
- expose a public AI Module management endpoint to browsers, plugins, or SDK clients;
- move configuration or encrypted payload storage into Host;
- grant AI Module authority over Host KEKs or ownership ledger state;
- implement the complete Host composition, UI, or terminal management workflow;
- claim cross-process consistency or crash recovery before those milestones are implemented and tested.
