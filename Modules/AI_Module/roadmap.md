# AI Module Roadmap

> **Purpose:** Record the evidence-based state of the PRIDE AI Module and guide the work required to make its Module runtime and AI SDK integration dependable for Core and other platform consumers.
>
> **Last reviewed:** 2026-12-16  
> **Status:** PRs #259–261 are merged. PR #264 adds a reusable Generation v1 provider conformance suite for Gemini, Ollama, and OpenAI, plus consistent provider-level `INVALID_REQUEST` and `CAPABILITY_UNSUPPORTED` classification. AI SDK Protocol CI run #77 passed all 14 steps, including AI Module tests and vet. This is provider contract-test evidence, not live-provider verification. Ollama live acceptance passed locally with `qwen3:1.7b`; no live OpenAI API call was run and Gemini live verification remains open.  
> **Scope:** `Modules/AI_Module`, `sdks/ai`, and their normative AI Module, AI SDK, AI Configuration, and AI Capability contracts.

This is an implementation roadmap, not a claim that the AI Module is production-ready. An adapter passing tests with a fake provider does not prove that a real provider/runtime is implemented. An opt-in live API test in the repository does not prove that it was executed successfully in CI or in the current audit.

The project-wide dependency order is tracked in the [root PRIDE roadmap](../../roadmap.md).

## 1. Current position

**The AI Module has a meaningful domain and execution foundation, but it is not yet a production-complete, provider-agnostic AI execution service.**

The repository contains configuration and credential domains, selection, execution orchestration, provider and implementation contracts, concrete Gemini, OpenAI Responses API, and Ollama providers, gRPC transport, and unit/integration tests.

The principal gaps are:

1. Gemini, Ollama, and OpenAI have concrete `text.generate` provider implementations. Ollama has live local runtime evidence; OpenAI has deterministic SDK-to-Module E2E evidence but no live API verification; Gemini live SDK-to-provider evidence remains open.
2. All three providers are registered in the standalone AI Module executable and selected configuration fails closed; deterministic OpenAI E2E is covered by PR #259 (PR-head CI #63 and merge CI #64 passed).
3. Ollama deterministic and live acceptance remain recorded in PRs #256–#258. Its live evidence is limited to `qwen3:1.7b` and the tested local configuration.
4. The canonical editable Protobuf schema is now `sdks/ai/proto/ai_sdk.proto`; SDK and Module bindings are generated from it with CI drift detection.
5. PR #244 added deterministic public SDK-server → Module → Gemini-adapter acceptance. PR #245 added TLS 1.3 mTLS and PR #246 added exact SDK service SPIFFE authorization. PR #247 adds mTLS and exact Host caller SPIFFE authorization on SDK ingress. Host-owned certificate provisioning/rotation remains open.
6. The concrete Gemini runtime currently implements `text.generate`; the broader AI Capability specification defines a wider capability surface that has not been demonstrated by the current runtime implementation.
7. Persistent configuration and encrypted credential stores are wired into the standalone executable; key provisioning, rotation, backup/restore, and operational recovery policy remain incomplete.
8. Provider/runtime lifecycle, observability, live provider evidence, credential operations, and broader conformance still need production acceptance. gRPC health/readiness and bounded transport/shutdown foundations are implemented.

**Do not integrate Core against assumptions that these gaps are already closed.**

## 2. Evidence-based implementation audit

### 2.1 Existing foundations

| Area | Evidence found | Assessment |
|---|---|---|
| AI Configuration domain | Configuration types, validation, service, stores, SQLite implementation and tests | Foundation exists; production composition and operational behavior still need verification |
| Credential domain | Credential service, encrypted store, SQLite implementation, key-source abstractions and tests | Foundation exists; production key management, rotation, backup/restore and deployment policy need verification |
| Active selection | Selection service, configuration-store adapter, SQLite-backed active state, and restart test | Durable selection is composed; behavior after configuration deletion/disablement still needs verification |
| Execution orchestration | Executor, configuration/credential resolution, implementation resolver and execution tests | Foundation exists |
| Provider abstraction | `provider.Provider`, provider request/response, resolver and client cache | Foundation exists; lifecycle/cache behavior must be generalized and verified for all concrete providers |
| Gemini | Concrete `RealProvider` using Google GenAI SDK; `text.generate`; provider factory; cache-aware adapter; error handling; tests | Concrete remote provider exists; live SDK-to-provider execution remains unverified |
| OpenAI | Concrete Responses API `RealProvider`, factory-backed adapter, and executable registration (PR #259) | `text.generate`; deterministic public SDK Server → AI Module → local Responses API test server E2E passed (PR-head CI #63, merge CI #64); live OpenAI API not run |
| Local | Configuration-resolved `implementation/local/Adapter` plus concrete Ollama provider (PR #255 merged) | Ollama implements non-streaming `text.generate` through `/api/generate`; loopback-only endpoint and configuration-selected model. Deterministic SDK E2E passed CI (PR #256, #53); live `qwen3:1.7b` acceptance passed locally in 110.48s (PR #257, #56) |
| AI Module gRPC | AI service server, transport mapper, error mapping, and transport/E2E-style tests | Transport foundation exists |
| AI SDK | Separate Go module, `pride.ai.v1` Protobuf/gRPC contract, SDK server, downstream client adapter, and test client | SDK-to-Module E2E, mTLS, exact peer identity authorization, bounded graceful shutdown, gRPC health/readiness, and transport ceilings are merged |
| Executable composition | `Modules/AI_Module/pride-ai-module/cmd/ai-module/main.go` | Persistent stores; Gemini, Ollama, and OpenAI registered; unsupported selected implementations fail closed (PRs #243, #255, #259) |
| Live Gemini test | Opt-in tests gated by `GEMINI_RUN_LIVE_API_TEST=1` (legacy test has a separate opt-in flag) | Test mechanism exists; audit did not execute or verify a live request |

### 2.2 Provider/runtime status

| Runtime target | Current evidence | Required next state |
|---|---|---|
| Gemini | Concrete provider implementation and opt-in live API tests | Production composition, capability conformance, credential/configuration lifecycle, and live SDK-to-provider E2E evidence |
| OpenAI | Concrete Responses API provider, configuration/model/credential resolution, bounded HTTP response, redirect rejection, cancellation, normalized HTTP errors, cleanup, deterministic SDK E2E (PR #259; CI #63/#64) | Live API acceptance remains opt-in and unrun; shared cross-provider conformance remains open |
| Ollama | Concrete HTTP provider, runtime registration, deterministic public SDK E2E (PR #256; CI #53), live public SDK acceptance with local `qwen3:1.7b` (PR #257; CI #56 and local run passed) | Complete shared provider conformance, lifecycle/configuration/error coverage; do not generalize this evidence beyond `text.generate` and the tested local setup |
| Other local runtimes | No concrete implementations found | Add through the stable provider contract when prioritized; do not claim support from the generic Local adapter alone |
| Other remote providers | No concrete implementations found in the audited tree | Extend through provider implementations without changing the public AI SDK contract |

A provider is **implemented** only when a concrete provider can execute the agreed capability against its real external API/runtime. A fake provider proves adapter/contract behavior only.

### 2.3 SDK and Protobuf audit

The only editable wire schema is `sdks/ai/proto/ai_sdk.proto`. The Module-side duplicate source was removed; both Go binding packages are generated reproducibly from the canonical schema with module-specific Go package mapping. CI verifies Buf lint, generation, and generated-file drift (PR #240). This removes independently edited protocol sources.

### 2.4 Production composition and transport audit

PR #243 replaced the integration-echo bootstrap with a Gemini-backed composition:

- SQLite-backed configuration and encrypted credential stores are opened at startup.
- First-run Gemini configuration is bootstrapped only when no active configuration exists; an existing user selection is preserved.
- The active configuration is resolved from persistent state, and only the Gemini implementation is registered. Unsupported selected implementations fail closed.
- The listener defaults to `127.0.0.1:50052`; this limits exposure but does not authenticate callers.
- The Module executable performs bounded graceful gRPC shutdown and closes its stores/provider cache.

PR #244 added deterministic SDK-server → Module → Gemini-adapter acceptance using a fake provider. PR #245 replaces the SDK-to-Module production default with TLS 1.3 mTLS and allows plaintext only under explicit loopback-only development mode. PR #246 requires an exact configured SDK SPIFFE URI SAN after client certificate chain verification. The SDK Server ingress uses mTLS and exact caller SPIFFE authorization in production mode; explicit insecure-local mode remains loopback-only.

### 2.5 Capability coverage

The AI Capability specification defines a broader capability model (including conversation, reasoning, planning, and generation). The inspected Protobuf currently defines a generic `Execute` envelope and canonical `TextGenerateInput/Output`; the concrete Gemini provider handles `text.generate`.

Before adding capability implementations, establish a capability matrix that distinguishes:

- specified by platform contract;
- represented by a versioned input/output schema;
- implemented by a concrete provider/runtime;
- covered by contract tests;
- verified against a real provider/runtime.

Do not imply that every capability listed in a stable specification is already executable merely because the generic `Execute` RPC accepts a capability string.

---

## 3. Target architecture and invariants

The target request path remains:

```text
Core / AI Capability
        |
        v
     AI SDK
        |
        v
    AI Module
        |
        +--> Configuration + user-selected implementation reference
        |
        +--> Credential boundary (secret material stays inside Module)
        |
        v
 Implementation / Provider resolver
        |
        +--> Remote provider (Gemini, OpenAI, ...)
        |
        +--> Local runtime (Ollama, ...)
        |
        v
 External AI service or local inference runtime
```

Architecture invariants:

1. AI SDK is the stable communication contract. It does not own provider selection, configuration, credentials, inference, or Memory.
2. AI Module owns AI Configuration, credential resolution boundary, implementation resolution, and execution dispatch.
3. A provider implementation translates PRIDE capability contracts to a provider/runtime API and normalizes results/errors.
4. Core and AI Capabilities never import provider SDKs or call provider APIs directly.
5. Provider selection remains governed by the user's selected AI Configuration. No silent provider fallback or automatic configuration switching.
6. Memory remains an independent Module. AI SDK metadata is not persistent conversation history or a Memory substitute.
7. New providers must be addable without changing Core or the public AI SDK contract, unless the capability contract itself intentionally evolves.
8. Secrets must never appear in logs, request metadata, public SDK messages, or diagnostics.

---

## 4. Milestone plan

### M0 — Contract and architecture alignment

**Status: Complete for the agreed M0 scope — Generation v1 semantics, canonical schema ownership, reproducible generation, and CI validation are complete. Remaining normative documentation wording is tracked as a focused documentation follow-up.**

- [x] Inspect AI Module and AI SDK repository layout and key runtime/transport files.
- [x] Compare the current AI Module and AI SDK Protobuf wire schemas.
- [x] Identify concrete provider implementations versus adapter-only packages.
- [x] Identify the current standalone Module executable composition.
- [x] Reconcile the AI Configuration and Capability contracts with actual implementation boundaries; remaining AI SDK/Module normative wording review is still required.
- [x] Publish a capability support matrix with explicit implementation/evidence status (`docs/capability-support-matrix.md`).
- [x] Record the canonical Protobuf source and generated-code policy (`docs/contract-alignment.md`).
- [x] Implement reproducible generation and CI drift detection for SDK and Module outputs (PR #240; workflow passed).
- [x] Define the minimum supported provider/runtime baseline for the first production milestone (Gemini remote + Ollama local, behind Generation v1).
- [x] Record explicit development-only versus production configuration behavior (`docs/contract-alignment.md`).

**Exit criteria:** Canonical schema ownership, provider support claims, capability coverage, and production composition target are explicit. PR #240 merged and its workflow passed Buf lint, generation, drift detection, tests, and vet for both Go modules. Remaining normative SDK/Module protocol wording is handled as a documentation maintenance item; it does not block provider runtime implementation.

### M1 — Provider runtime foundation

**Goal:** Establish concrete remote and local runtime implementations behind the existing provider contract.

#### M1.1 Gemini completion

- [x] Keep the current real Gemini provider as the reference implementation.
- [ ] Verify supported model/configuration validation and safe diagnostics.
- [ ] Verify provider-specific cancellation/deadline behavior, provider error normalization, empty/malformed responses, and client lifecycle. The public SDK → Module → provider propagation path is covered by the current branch's deterministic E2E test; real Gemini API cancellation remains unverified.
- [ ] Run and record an opt-in live Gemini request using a test credential outside source control.
- [x] Add deterministic Module gRPC E2E coverage from the public Module RPC through configuration/credential resolution, Gemini adapter/cache, and the concrete provider implementation (external Gemini API is faked).
- [x] Verify the public SDK Server → AI Module → Gemini adapter path with a deterministic fake provider (PR #244 merged; CI passed).
- [ ] Run and record an opt-in live Gemini request through the final SDK → Module → Gemini path using a test credential outside source control.
- [ ] Ensure cache invalidation follows configuration/credential changes and retired clients close after active leases complete.

#### M1.2 OpenAI provider

- [x] Implement a concrete OpenAI `provider.Provider` using the Responses API and bounded standard-library HTTP client (PR #259 merged).
- [x] Define endpoint, model, and API-key credential resolution in AI Configuration; remote endpoints require HTTPS and HTTP is allowed only for loopback test endpoints (PR #259 merged).
- [x] Map Generation v1 `TextGenerateInput/Output` to Responses API input and output text (PR #259 merged).
- [x] Normalize authentication, authorization, rate-limit, timeout, invalid-request, unavailable, malformed-response, and empty-output failures (PR #259 merged).
- [x] Bound response bodies, disable redirects, propagate caller context, avoid hidden retries, and clear the provider's retained credential copy after each execution (PR #259 merged).
- [x] Add unit tests with HTTP fakes and an opt-in live API test (PR #259 merged; live test not run and may incur API charges).
- [x] Verify end-to-end execution through public AI SDK Server → AI Module → concrete provider using a deterministic HTTP test runtime (PR #259 merged; PR-head CI #63 and merge CI #64 passed).

#### M1.3 Local runtime provider — Ollama baseline

- [x] Implement a concrete Ollama `provider.Provider` for the canonical `text.generate` capability using the Ollama `/api/generate` endpoint (PR #255 merged).
- [x] Resolve model from the selected AI Configuration and optional endpoint from connection parameters; default to `http://127.0.0.1:11434` and reject non-loopback endpoints (PR #255 merged).
- [x] Map canonical `TextGenerateInput/Output`, disable streaming for Generation v1, and bound response bodies to 4 MiB (PR #255 merged).
- [x] Propagate caller cancellation/deadlines through `http.NewRequestWithContext`; report unavailable runtime, HTTP/model errors, malformed/empty output (PR #255 merged). Runtime shutdown behavior remains externally owned by Ollama.
- [x] Add deterministic HTTP tests for request mapping, model selection, cancellation, invalid endpoint, unexpected credentials, and model-not-found responses (PRs #255–256 merged; CI #53 passed where noted).
- [x] Add an opt-in public SDK Server → AI Module → Ollama acceptance test against an explicitly configured local daemon/model (PR #257 merged; CI #56 passed; local live run passed on 2026-12-12 with `qwen3:1.7b`, 110.48s, 122 generated characters).
- [x] Add deterministic public SDK Server → AI Module → Ollama E2E acceptance using an HTTP test runtime (PR #256 merged; CI #53 passed).

#### M1.4 Extensibility and additional providers

- [ ] Confirm a new provider can be registered without modifying Core or the public AI SDK.
- [x] Define a provider conformance suite reusable by remote and local implementations (PR #264; AI SDK Protocol CI #77 passed).
- [ ] Add other providers/runtimes only as separate implementation work (for example Anthropic, OpenRouter, LM Studio, llama.cpp, or vLLM).
- [ ] Do not advertise a provider/runtime as supported until it passes the conformance gate.

**M1 exit criteria:** At least one remote provider and one local runtime execute a shared baseline capability through the real SDK-to-Module path. Additional providers remain independently pluggable.

### M2 — Configuration, credentials, and durable state

**Goal:** Make configuration and credential state safe to operate through Host authority while keeping encrypted payload ownership inside the AI Module.

**Overall status: In progress.** Host-owned credential provisioning is now connected across the Host and AI Module contracts (PRs #316–#319). This is not the full Host composition and does not close the remaining configuration-management, crash-recovery, operational-redaction, or cross-process persistence gates.

#### M2.1 — Durable configuration foundation

**Status: Implemented; cross-process suitability remains unverified.**

- [x] Persist configuration and active selection in the production Module composition (PR #243).
- [x] Verify active selection survives restart (PR #243).
- [x] Cover SQLite restart persistence and corruption/schema-migration regressions (PR #270).
- [x] Cover concurrent reads (PR #271).
- [x] Cover concurrent Create/Select writes through one store instance (PR #272).
- [ ] Define and test behavior when the selected configuration is disabled, deleted, or becomes invalid.
- [ ] Verify cross-process access/locking and production workload suitability; current tests do not establish multi-process guarantees.

**Exit criteria:** Configuration and selection behavior is deterministic across supported restarts and concurrent access patterns, including invalidation and deletion.

#### M2.2 — Host-owned key custody and envelope foundation

**Status: Implemented foundation; operational key lifecycle remains open.**

- [x] Define Host ownership and target application-data key lifecycle policy (ADR-017, PR #282).
- [x] Specify Envelope v1 format and deterministic test vector.
- [x] Implement Envelope v1 codec and strict parsing/authentication tests (PR #284).
- [x] Define Host-to-workload key-provider contract and remove raw KEK from the AI Module provider boundary (PR #285).
- [x] Establish the canonical Host package boundary for this narrow subsystem (PR #286).
- [x] Implement Linux file-backed KEK storage with rotation and retained historical keys (PR #287).
- [ ] Define and verify KEK backup, restore, loss recovery, and retirement procedures.
- [ ] Decide whether the Linux file-keystore threat model is acceptable for the initial deployment or must be replaced by a stronger platform key-custody backend.
- [ ] Add operational evidence for key rotation while old envelopes remain readable.

**Exit criteria:** Host can durably retain and select KEKs under an explicitly accepted threat model, with tested recovery and retirement procedures.

#### M2.3 — Durable Host ownership and credential lifecycle

**Status: Implemented lifecycle foundation; production composition is intentionally deferred.**

- [x] Add Host ownership ledger, authorization projection, revocation, and startup recovery coordinator (PR #300).
- [x] Make AI Module payload deletion idempotent (PR #301).
- [x] Add private Host-to-Module credential lifecycle control RPC (PR #302).
- [x] Add Host mTLS lifecycle client and payload-deletion adapter (PR #303).
- [x] Verify revoke/recovery ordering over real SQLite + mTLS lifecycle E2E, including restart recovery (PR #305).
- [x] Resolve the pending-record / provisioning-wrap creation-order deadlock (ADR-018, PR #306).
- [x] Verify payload existence before activation and define startup recovery of abandoned pending records (PR #307).
- [x] Persist bounded provisioning attempts and invalidate them on expiry/recovery/revocation (PR #308).
- [x] Scope initial DEK wrapping to one pending provisioning attempt and operation fingerprint (PR #309).
- [ ] Add multi-process/multi-Host coordination or explicitly enforce and verify the single-owner deployment invariant.
- [ ] Add durable audit persistence, lifecycle metrics, and operational recovery diagnostics without secret exposure.

**Exit criteria:** Host lifecycle transitions remain correct across restart and failures, and the supported deployment topology has an enforced ownership/coordination model.

#### M2.4 — AI Module Host key-service integration

**Status: Implemented for Linux; other operating systems fail closed.**

- [x] Implement Linux HostKeyProvider over authenticated Unix-domain IPC with peer UID/GID verification (PR #311).
- [x] Wire Host-backed Envelope v1 credential storage into the AI Module runtime and prohibit implicit legacy-key fallback (PR #312).
- [ ] Implement and verify equivalent authenticated Host key-provider transports for Windows and macOS, or explicitly scope initial support to Linux.
- [ ] Verify startup readiness against actual Host key availability and decryptability of every persisted credential, not envelope structure alone.
- [ ] Verify orderly shutdown, Host unavailability, and restart behavior in the composed runtime.

**Exit criteria:** The Module uses Host-owned key authority for every supported deployment profile and fails closed when Host key operations are unavailable.

#### M2.5 — Legacy credential ownership and migration

**Status: Migration engine implemented; trusted adoption workflow and production migration remain open.**

- [x] Implement resumable Envelope v1 migration with compare-and-swap updates and payload verification (PR #313).
- [x] Audit legacy credential ownership evidence and reject unsafe automatic ownership inference (PR #314).
- [x] Define Host-controlled administrative ownership attestation and approval boundaries (ADR-020, PR #315).
- [ ] Implement the trusted operator inspection/approval backend and bind approval to a fresh, canonical inventory digest.
- [ ] Define and test the adoption lifecycle that creates Host ownership records only after explicit approval and payload verification.
- [ ] Define handling for shared legacy credential references and ambiguous/multiple workload ownership.
- [ ] Add an operator-run migration workflow with backup/restore preflight, stop-writer requirements, resumability, and post-migration verification.
- [ ] Prove normal Host-authorized Wrap/Unwrap works for every migrated credential before retiring the legacy key path.

**Exit criteria:** Legacy credentials are adopted only through accountable, auditable approval; migration is resumable and recoverable without automatic ownership grants.

#### M2.6 — Host-issued credential provisioning

**Status: Host provisioning is wired through standalone first-run bootstrap; public management and crash reconciliation remain open.**

- [x] Issue canonical credential references from Host during provisioning (PR #316).
- [x] Expose authenticated Host Begin/Activate provisioning RPCs and derive workload identity from the authenticated peer (PR #317).
- [x] Verify Module payload presence and Envelope v1 structure over the private mTLS lifecycle channel before activation (PR #318).
- [x] Add AI Module Host provisioning client and service: Begin → provisioning-scoped DEK wrap → create-only ciphertext persistence → Activate (PR #319).
- [x] Ensure payload collision cannot overwrite an existing credential and activation is never requested before durable payload insertion (PR #319).
- [x] Wire Host provisioning into the standalone executable's first-run Gemini/OpenAI bootstrap; Host-backed composition uses the same HostKeyProvider for Envelope v1 storage and provisioning, while explicit legacy mode remains compatibility-only (M2.6.3).
- [ ] Add and verify integration coverage from management request through Host issuance, encrypted persistence, activation, reference resolution, and provider execution (PR #328 adds the contract-level acceptance test; CI pending).
- [x] Expose an authenticated, owner-scoped Host lifecycle status query for pending/active/revoking/revoked credential references (Host PR #325 merged; Host and AI SDK Protocol CI passed).
- [x] Implement durable recovery for post-reference provisioning windows (PR #326 merged) and the pre-journal Begin response-loss window (PR #327 merged; Host Credential Lifecycle and AI SDK Protocol CI passed).

**Exit criteria:** Every production-created credential has a Host-issued reference and active Host ownership before it can be resolved for provider execution; uncertain outcomes are reconcilable after process restart.

#### M2.7 — Configuration and credential management lifecycle

**Status: Partially implemented at service layer; authenticated Host-to-Module management integration remains open.**

- [x] Validate caller-supplied credential references before configuration persistence and compensate newly created credentials on failed configuration writes (PR #274).
- [x] Enforce SQLite credential-reference integrity and concurrent create/delete behavior (PR #277).
- [x] Implement scoped credential rotation using a new reference and compare-and-swap replacement (PR #278).
- [x] Implement service-level configuration deletion with provider-cache invalidation before deletion (PR #279).
- [x] Add a Host-backed credential rotation service path; replacement credentials are Host-provisioned and failed reference swaps trigger Host revocation (PR #334 merged; AI SDK Protocol merge workflow #215 passed).
- [x] Define credential deletion semantics for shared references and reject deletion while any configuration still references the credential (PR #277 SQLite referential-integrity and concurrent create/delete tests).

**Management RPC delivery milestones**

- [x] **M2.7.1 — Trust boundary and contract:** define a private Host-to-AI-Module management service, separate from the workload-facing AIService.Execute; require the dedicated mTLS control-plane listener and exact Host SPIFFE identity. Host remains responsible for caller/operator authentication and authorization; Module must not trust caller-supplied user or role metadata (PR #337 merged; Host and AI SDK Protocol CI passed).
  - The separate `pride.ai.management.v1` service is registered only on the existing dedicated lifecycle mTLS listener. The listener enforces TLS 1.3 and the exact configured Host SPIFFE identity. M2.7.1 establishes the Module-side trust boundary; Host-side operator authentication/authorization gateway remains future work.
- [ ] **M2.7.2 — Read-only management surface:** expose list/get configuration state and credential-reference metadata without returning credential plaintext, ciphertext, DEKs, KEKs, provisioning handles, or other secret material.
  - PR in progress: adds stable keyset-paginated list/get RPCs on the private listener. Responses use an explicit metadata allow-list (configuration identity, implementation, enabled state, and opaque credential reference); arbitrary connection parameters and all credential payload material are excluded.
- [ ] **M2.7.3 — Configuration create and select:** expose validated create/select operations through the authenticated management service; secret-bearing create requests must use Host-backed provisioning in production composition.
  - PR #339 is implementing create/select RPCs on the private mTLS listener. Secret bytes use a dedicated request field, are size-bounded and cleared after handling; sensitive-looking connection-parameter keys are rejected. New configurations remain unselected until an explicit Select call. Credential-bearing management creation (new secret or existing credential reference) fails closed if Host credential authority is unavailable; it cannot fall back to legacy Module credential storage or accept an unverified reference.
- [ ] **M2.7.4 — Configuration update and delete:** define patch semantics, active-configuration behavior, and safe provider-cache invalidation before exposing mutations.
- [ ] **M2.7.5 — Credential rotate and delete:** expose Host-backed rotation and shared-reference-safe deletion; preserve compare-and-swap semantics and never revoke a credential still referenced by any configuration.
- [ ] **M2.7.6 — Cross-process consistency:** coordinate mutation serialization, configuration revision/CAS, provider-cache invalidation, and recovery across multiple AI Module processes.
- [ ] **M2.7.7 — Lifecycle acceptance:** verify selected-configuration behavior after disablement, deletion, and invalid state; add authenticated cross-process tests from Host request through persistence and provider execution.

**Boundary decision proposed by ADR-021:** management RPC is a private Host-to-Module control-plane contract, not a workload-facing SDK API and not a direct UI endpoint. The canonical Host remains the only external management gateway. The Module owns configuration and encrypted-payload persistence; Host owns administrative authorization and credential lifecycle authority. Secret-bearing requests are permitted only over the authenticated control plane and must never be copied into logs or metadata.

PR #334 closes the Host-backed rotation service-path gap for compositions that explicitly use the Host provisioner. It does not add management RPC, cross-process coordination, or reconciliation for a crash between Host provisioning and configuration reference replacement; those remain explicit M2.7/M2.8 requirements.

**Exit criteria:** All management mutations pass through one authenticated Host gateway and preserve referential integrity, active-selection semantics, credential ownership, and provider-cache correctness.

#### M2.8 — Crash recovery, redaction, and acceptance evidence

**Status: Partially implemented; operational gates remain open.**

- [x] Add public gRPC AIError metadata sanitization and audit current production metadata producers (PR #280).
- [ ] Reconcile orphan credentials if rotation crashes after creating the replacement but before reference replacement (not covered by PR #334).
- [ ] Invalidate/recreate cached provider clients after a crash that occurs after reference replacement.
- [ ] Audit and sanitize application logs, panic/crash diagnostics, and support bundles; the PR #280 audit covered public gRPC error metadata only.
- [ ] Add end-to-end tests for credential reference resolution and configuration lifecycle across Module restart.
- [ ] Add fault-injection tests for each durable write / reference-swap / activation boundary.
- [ ] Restrict in-memory stores to explicit test/development composition and verify production startup cannot select them accidentally.
- [ ] Publish a support/evidence matrix separating implemented, unit-tested, integration-tested, restart-tested, and live-verified behavior.

**Exit criteria:** Credential/configuration operations recover deterministically from supported crash windows, diagnostics do not disclose secrets, and production claims are backed by repeatable acceptance evidence.

**M2 overall exit criteria:** All M2.1–M2.8 exit criteria are met for the explicitly supported deployment profile. M2 must not be marked complete merely because Host provisioning APIs or the Module provisioning service exist; production management integration, restart reconciliation, legacy migration/adoption, operational redaction, and cross-process behavior remain required.

### M3 — AI SDK contract and transport hardening

**Goal:** Make the public SDK a stable, secure, versioned boundary.

- [ ] Keep `sdks/ai/proto/ai_sdk.proto` as the canonical editable wire schema unless a documented architecture decision replaces it.
- [x] Generate SDK and Module Go bindings reproducibly from the canonical schema, accounting for each module's Go package path (PR #240).
- [x] Add CI drift detection so generated bindings cannot silently diverge (PR #240).
- [ ] Align the SDK specification, protocol specification, boundary design, usage guide, and README with actual behavior; remove stale Draft/Stable contradictions.
- [ ] Define compatibility rules for additive fields, unknown fields, capability payload evolution, and breaking changes.
- [x] Define and enforce request/response transport ceilings (1 MiB inbound, 4 MiB outbound), 16 KiB HTTP/2 metadata/header-list limits, and ResourceExhausted rejection for oversized inbound messages; future UI policy may lower effective payload budgets but cannot override transport safety ceilings.
- [x] Define and implement the initial production SDK Server → AI Module transport profile using TLS 1.3 mTLS; restrict plaintext to explicit loopback-only development mode (PR #245).
- [x] Require a client certificate at the AI Module gRPC boundary and reject insecure-local non-loopback listener/target addresses (PR #245).
- [x] Require the exact configured SDK SPIFFE URI SAN after mTLS chain verification (PR #246).
- [ ] Implement Host-owned certificate issuance, trust-root scope, identity assignment, and rotation according to accepted ADR-016 and the Host Workload Identity Provisioning Contract v1. Current SDK/Module runtimes still consume provisioned files and exact SPIFFE identities.
- [x] Add bounded graceful shutdown to the standalone AI SDK Server (PR #251 merged; CI passed); the AI Module already has bounded graceful shutdown.
- [x] Add standard gRPC health/readiness to the AI Module and SDK Server, including downstream Module connectivity reporting (PR #252 merged).
- [ ] Define bounded deadline and connection retry policies while preserving caller cancellation and avoiding hidden retries that could duplicate execution.
- [x] Add public SDK → Module → provider E2E tests proving caller cancellation and deadline reach the provider context (PR #254 merged; CI passed). Remaining malformed payload, unknown-field, and remote-error coverage stays open.

**M3 exit criteria:** One canonical protocol source, reproducible generated bindings, documented compatibility policy, and a production-appropriate authenticated transport profile.

### M4 — Production Module composition

**Goal:** Replace the integration echo bootstrap with an explicit, configurable composition of real domain services.

- [x] Replace the integration-echo executable composition with the Gemini-backed runtime composition (PR #243).
- [x] Build a composition root wiring persistent configuration, encrypted credentials/key source, durable selection, Gemini provider factory/cache, implementation resolver, execution, gRPC transport, and lifecycle (PR #243).
- [x] Register Gemini and Ollama implementations; unsupported selected implementations fail closed (PR #255 merged).
- [x] Register the OpenAI implementation through a configuration-resolved provider factory (PR #259 merged).
- [x] Bootstrap initial Gemini configuration from environment variables only when no active configuration exists; persist configuration and encrypted credentials (PR #243).
- [x] Default the Module listener to loopback; authenticated transport remains a separate requirement (PR #243).
- [x] Validate key/configuration bootstrap and fail closed for unsupported active implementations (PR #243).
- [x] Add standard gRPC health/readiness to the AI Module runtime (PR #252 merged); readiness reflects successful composition, not external provider availability.
- [x] Implement bounded graceful gRPC shutdown and provider/store cleanup (PR #243).
- [ ] Ensure provider cache/client close errors are observable without leaking sensitive data.
- [ ] Add a reproducible local development mode with explicit fake/test providers.

**M4 exit criteria:** The production executable can start with persistent state and explicitly configured providers, reports readiness accurately, and shuts down cleanly. The echo harness is clearly development/test-only.

### M5 — Capability and provider conformance

**Goal:** Prove that implementations behave consistently through the stable contract.

- [ ] Publish a matrix for each capability and provider/runtime: unsupported, implemented, contract-tested, live-verified.
- [x] Validate capability-specific `Any` type URLs and payload semantics, not only that `Any` is non-nil (PR #264; nil, non-Any, wrong type URL, empty/whitespace prompt cases pass for all three providers; CI #77).
- [x] Define shared conformance fixtures for text generation (and each later capability) (shared Generation v1 suite runs against Gemini, Ollama, and OpenAI; PR #264, CI #77).
- [x] Verify output normalization and metadata rules (canonical output type, non-empty text, provider/model metadata; PR #264, CI #77).
- [x] Add a shared adapter-boundary error normalizer for Gemini, Ollama, and OpenAI; verify standardized error category, request ID, and cause preservation with adapter tests (PR #261 merged; merge CI passed).
- [x] Classify provider-level invalid payloads as `INVALID_REQUEST` and unsupported capabilities as `CAPABILITY_UNSUPPORTED` for Gemini, Ollama, and OpenAI (PR #264; CI #77 passed).
- [ ] Verify cancellation, timeout, retry policy, rate limits, and resource cleanup.
- [ ] Verify user-selected configuration is honored and no hidden fallback occurs.
- [ ] Verify credentials never cross the public AI SDK boundary.
- [ ] Run real provider/runtime E2E tests as opt-in acceptance jobs with secrets supplied securely.
- [ ] Record test evidence per supported provider/runtime; do not mark opt-in tests as passed when skipped.

**M5 exit criteria:** Every advertised provider/capability pair has repeatable contract evidence, and every production-supported pair has real runtime evidence.

### M6 — Core and Host integration readiness

**Goal:** Make AI Module a stable dependency for Core without leaking internal implementation details.

- [ ] Publish the stable SDK contract and consumer integration guide.
- [ ] Verify Core can call AI capabilities only through the public AI SDK contract.
- [ ] Verify Host owns AI Module process/lifecycle composition and configuration injection.
- [ ] Define how AI Module readiness and failure affect Host readiness without silently disabling required AI workflows.
- [ ] Add Host-level E2E tests for provider selection, unavailable provider, configuration changes, cancellation, and graceful shutdown.
- [ ] Verify AI Module can evolve provider implementations without requiring Core changes.
- [ ] Document deployment requirements, secret provisioning, supported runtimes, and operational diagnostics.

**M6 exit criteria:** Core and Host consume AI through the public contract, and provider implementation changes remain isolated within AI Module.

---

## 5. Required acceptance matrix

Do not mark a row supported until its required evidence exists.

| Dimension | Minimum acceptance evidence |
|---|---|
| Provider implementation | Concrete provider client; no fake-only implementation |
| Capability | Canonical input/output schema and semantic validation |
| Configuration | Invalid/missing/disabled configuration fails safely |
| Credentials | Secret resolution remains inside AI Module; no secret leakage |
| Runtime lifecycle | Timeout, cancellation, close, restart, and cache invalidation verified |
| Errors | Provider-specific failures map to stable PRIDE errors |
| SDK boundary | Real SDK client → SDK server → AI Module → provider path |
| Transport | Authenticated production profile and bounded payload/deadline behavior |
| Persistence | Restart, migration, backup/restore, and key-management behavior verified |
| Observability | Correlation IDs and useful diagnostics without secret exposure |
| Compatibility | Generated bindings and protocol compatibility checks pass |
| Documentation | Setup, supported capability/provider matrix, and limitations are current |

## 6. Non-goals and guardrails

- The AI Module does not own workflow planning or task orchestration; those belong to Core.
- The AI Module does not own persistent Memory or conversation-history policy.
- The AI SDK does not select providers, models, or configurations.
- The AI Module does not install or manage local model files; external runtimes own model installation and storage.
- Do not put vendor-specific fields into the public SDK request envelope merely to support one provider.
- Do not silently fall back to Gemini, OpenAI, Ollama, or another configuration when the user's selected configuration fails.
- Do not treat an adapter, mock test, or skipped live test as proof of real provider support.
- Do not duplicate protocol definitions as independently maintained sources of truth.
- Do not enable production insecure gRPC transport as a convenience default.

## 7. M0 alignment artifacts

- [AI contract alignment](docs/contract-alignment.md) records ownership boundaries, configuration/credential resolution, Protobuf source policy, first provider baseline, and development-versus-production behavior.
- [Capability support matrix](docs/capability-support-matrix.md) distinguishes specified capabilities from protocol representation, concrete provider operations, SDK-to-Module evidence, and live verification.
- The AI Configuration specification was clarified so configuration and credential resolution belong to the AI Module, not the AI SDK.
- [Generation v1 contract](docs/generation-v1-contract.md) formalizes the stable `text.generate` operation and its narrow single-turn semantics.
- [ ] Review and reconcile remaining normative AI SDK/Module protocol wording where it contradicts the implemented boundary.
- [x] Implement reproducible Protobuf generation and CI drift detection (PR #240; workflow passed).

## 8. Immediate next PR sequence

1. **Completed — Gemini runtime composition (PR #243):** persistent configuration, encrypted credentials, durable selection, Gemini provider registration, fail-closed startup, loopback binding, and bounded shutdown are merged.
2. **Completed — SDK-to-Module acceptance (PR #244):** public SDK Server → AI Module → Gemini adapter path passes deterministic E2E using a fake provider; live Gemini API remains an opt-in test.
3. **Completed — SDK-to-Module mTLS (PR #245):** TLS 1.3 mutual authentication and explicit loopback-only plaintext development mode.
4. **Completed — SDK service identity authorization (PR #246):** exact SPIFFE URI SAN authorization after certificate-chain verification.
5. **Completed — authenticated SDK ingress (PR #247 merged; CI passed):** TLS 1.3 mTLS and exact Host caller SPIFFE URI SAN; plaintext remains loopback-only.
6. **Completed — Host identity ownership (PR #248 merged):** ADR-016 assigns identity lifecycle ownership to the canonical Host.
7. **Completed — gRPC health/readiness (PR #252 merged):** expose process liveness and execution readiness on both AI gRPC servers; SDK readiness follows downstream Module connectivity. Provider API reachability is not implied by composition readiness.
8. **Completed — transport and cancellation conformance (PRs #253–#254 merged):** enforce payload/metadata ceilings and verify caller cancellation/deadlines reach the provider through the public SDK path.
9. **Completed — deterministic Ollama public SDK E2E (PR #256 merged; CI #53 passed):** the authenticated SDK path reaches the concrete provider against a deterministic HTTP runtime.
10. **Completed — live Ollama acceptance (PR #257 merged; CI #56 passed):** local `qwen3:1.7b` executed through the public SDK → AI Module → Ollama path; local run passed in 110.48s and returned 122 characters with provider/model metadata verified.
11. **Completed — OpenAI concrete provider (PR #259 merged; PR-head CI #63 and merge CI #64 passed):** concrete Responses API `text.generate` provider, explicit configuration bootstrap, bounded HTTP handling, and deterministic public SDK Server → AI Module → local HTTP test runtime E2E. Live API acceptance remains opt-in and unrun.
12. **Partially completed — shared provider conformance (PR #264; CI #77 passed):** reusable Generation v1 suite now runs against Gemini, Ollama, and OpenAI. Canonical output, metadata, invalid `Any`/prompt validation, unsupported capability classification, and already-cancelled context cases pass. Remaining work includes provider-specific in-flight deadline/cancellation and cleanup consistency, broader error/rate-limit/retry behavior, configuration-selection/no-fallback verification, and live Gemini acceptance. OpenAI live API acceptance remains optional and potentially billable.
13. **Gemini live verification:** run opt-in live acceptance only with a valid externally supplied credential; do not require paid OpenAI usage.
14. **Host identity runtime integration:** implement Host-owned issuance, trust-root lifecycle, and rotation in the Host phase; the AI SDK and Module remain credential consumers and must not own PKI.

PRs should remain focused, but each feature PR must include its tests and documentation. Update this roadmap in the same PR whenever the status or dependency order changes.

**Current recommendation:** Ollama has deterministic and live local SDK E2E evidence; OpenAI has a concrete provider and deterministic SDK E2E evidence (PR #259, CI #63/#64), but no live API evidence; Gemini live SDK-to-provider execution remains unverified. Do not treat this as full AI Module production readiness: shared provider conformance, broader capability coverage, operational credential lifecycle, and Host-owned identity provisioning/rotation remain open. Keep Core integration blocked until the remote-provider baseline and remaining contract/operational gates are also satisfied.

## 9. Gemini runtime composition (PR #243 merged)

The standalone AI Module executable now uses a persistent, Gemini-backed runtime composition rather than the integration-only `integration.echo` harness.

- [x] Open persistent SQLite configuration storage from `PRIDE_AI_MODULE_DB` (default: `pride-ai-module.db`).
- [x] Store credentials through encrypted SQLite using a 32-byte base64 key from `PRIDE_AI_CREDENTIAL_ENCRYPTION_KEY`.
- [x] Bootstrap the first Gemini configuration only when no active configuration exists, using `GEMINI_API_KEY` and `PRIDE_AI_GEMINI_MODEL`; never overwrite an existing selection.
- [x] Resolve active selection from the same persisted configuration state rather than a separate in-memory selection store.
- [x] Register the real Gemini provider factory behind the existing cache-aware Gemini adapter.
- [x] Default the gRPC listener to loopback (`127.0.0.1:50052`) rather than exposing an unauthenticated listener on all interfaces.
- [x] Verify Module tests, formatting, vet, and CI on PR #243; its AI SDK Protocol workflow passed all 13 steps.
- [x] Add deterministic public SDK-server → AI Module → Gemini-adapter E2E acceptance (PR #244 merged; fake provider, no live Gemini API).
- [x] Add TLS 1.3 mTLS on the SDK Server → AI Module hop (PR #245).
- [x] Authorize the SDK Server using an exact SPIFFE URI SAN configured by `PRIDE_AI_MODULE_ALLOWED_CLIENT_SPIFFE_ID` (PR #246).
- [x] Authenticate SDK ingress with TLS 1.3 mTLS and exact Host caller SPIFFE URI SAN authorization (PR #247 merged); keep insecure-local ingress loopback-only.
- [ ] Record live Gemini API evidence only when the opt-in test is actually run with a valid user-supplied key.

This composition is not a production-readiness declaration. Both SDK-to-Module and Host-to-SDK process boundaries now use authenticated mTLS in production mode; Host-owned certificate provisioning and rotation remain open. The deterministic SDK path uses a fake provider and does not establish a live Gemini API request; live execution remains unverified.


## 10. Configuration deletion cache lifecycle follow-up

PR #279 adds a service-level configuration deletion operation that requires a
provider cache invalidator. The operation verifies the target configuration,
invalidates registered implementation caches, and only then deletes the
configuration. Invalidation failure leaves the configuration intact; a later
storage deletion failure after successful invalidation is safe because clients
can be recreated. Credential records remain independent and are not deleted.

The resolver invalidates every registered implementation that advertises the
cache invalidation contract and aggregates failures rather than stopping after
the first provider. Unit tests cover all-provider invalidation, aggregated
errors, fail-closed service deletion, missing configuration, and invalidation
failure. These are implementation changes under review; do not mark the
lifecycle gate complete until PR CI passes.

Important boundary: direct low-level `ConfigurationStore.Delete` calls do not
perform cache invalidation. Runtime management callers must use
`ConfigurationService.Delete(ctx, ref, resolver)`. The current standalone
executable has no public configuration-management RPC, so this PR establishes
the service-level operation and contract; it does not claim that an external
management API or UI is already wired.


## 11. Public error metadata secret redaction

PR #280 is merged. The gRPC error serialization boundary recursively
sanitizes metadata before constructing the public AIError detail. Sensitive
keys and recognized secret formats are redacted; nested maps and collections
are copied; ordinary operational metadata is preserved. Tests cover nested
metadata, common secret formats, preservation of safe fields, and
non-mutation of caller-owned metadata.

AI SDK Protocol CI run #48987365151 passed all 14 steps on merged head
`210ae622c063242578bcccd66f47bacefbb8ac2f`, including proto lint,
generated-code drift, AI SDK tests/vet, and AI Module tests/vet.

The producer audit covered all 58 non-test Go files under
`Modules/AI_Module` on the merged baseline. No production `WithMetadata`
call site or direct production `AIError.Metadata` population was found.
Current Gemini, Ollama, and OpenAI `provider.Response.Metadata` contains
provider/model identifiers for successful execution responses; this is not
error metadata. Provider causes are not serialized into the public AIError
detail.

The gate for public gRPC error metadata sanitization and the current producer
audit is complete. This is defense in depth, not a general-purpose secret
detector. Opaque secrets under innocuous keys or unrecognized formats cannot
be reliably detected. Future error-metadata producers require their own
tests and must never attach credentials or raw provider response bodies.
Redaction for logs, crash diagnostics, and support bundles remains open.


## 12. Versioned credential envelope v1 and Host key service

PR #284 merged the v1 envelope codec and deterministic cryptographic tests.
The codec remains opt-in and is not wired into production composition.

- [x] Validate the deterministic 130-byte envelope vector.
- [x] Validate strict binary parsing, 1 MiB maximum size, fixed nonce/tag/key
  lengths, supported version/suite rejection, and trailing-byte rejection.
- [x] Verify payload and wrapped-DEK authentication bind the credential
  reference, key ID, format version, suite, and distinct domain strings.
- [x] Verify per-write DEK generation and independent payload/wrapping nonces.
- [x] Keep the legacy `Encryptor` contract and production composition
  unchanged until an explicit migration path is ready.
- [x] Define the Host Credential Key Service protocol and authorization
  contract; this PR also removes raw KEK material from the AI Module provider
  interface. The protocol is not a running Host service.
- [ ] Implement Host-authenticated local IPC, OS peer authentication, workload
  registration lookup, and purpose/resource-scope authorization.
- [ ] Implement Host KEK custody, active-key selection, key retention, audit,
  and non-secret error mapping.
- [ ] Add resumable SQLite migration with compare-and-swap updates and mixed
  legacy/v1 recovery tests.
- [ ] Add crash-safe DEK rewrapping, backup/restore validation, and retirement
  evidence.

The v1 codec and protocol are implementation foundations, not production key
management. They do not provision or persist KEKs, select a platform keystore,
migrate legacy records, rotate KEKs, or back up/restore key material. CI and
merge evidence are required before the protocol/codec gates are marked complete.


## 13. Host credential provisioning crash recovery (PR #326)

PR #326 adds a Module-owned SQLite provisioning journal containing only the
Host-issued credential reference, lifecycle phase, and timestamps. The
Host-backed standalone composition opens the journal in the same database file
as encrypted credential payloads and runs recovery before first-run bootstrap
or request serving.

Recovery queries Host's owner-scoped lifecycle status. Active records are
retained only when the encrypted payload has a structurally valid Envelope v1
record; pending and revoking records are sent through Host revocation and must
reach revoked; revoked records are removed from the journal. Unknown state,
status-query failure, or an invalid active payload fails startup closed.

PR #326 tests the lost Activate response after Host commit, journal persistence
across SQLite reopen, active-state recovery, and pending-state cleanup. These
tests are deterministic Host-RPC contract tests, not live Unix-socket Host
process tests. PR #327 closes the pre-journal Begin response-loss window using
a caller-stable request ID, Host-side idempotency mapping, and durable Module
intent replay. Do not mark all of M2.6 complete until end-to-end management
acceptance and supported deployment-profile gates are verified.


## 14. Pre-journal Host Begin crash window (PR #327)

PR #327 adds a durable AI Module `begin_intent` row before calling Host and
adds a Host-scoped idempotency mapping for Begin requests. The mapping is
scoped by authenticated installation, workload, and purpose; Host stores only
the request-ID digest and request fingerprint. Replaying an identical request
returns the same credential reference and rotates the one-time handle hash
without extending the initial TTL. Reusing the request ID with changed
parameters is rejected.

On restart, an unresolved begin intent is replayed to Host, bound to the
canonical credential reference, and reconciled through the authoritative
lifecycle status. Pending/revoking or unexpectedly active orphaned records are
revoked and verified as revoked before the journal row is cleared. Expired or
already-revoked attempts are returned without a usable handle and are safely
reconciled. PR #327 merged to main at merge commit `ce90f26`; Host Credential
Lifecycle and AI SDK Protocol workflows passed. The broader management-to-provider
acceptance and supported-platform gates remain open.


## 15. Host provisioning management-to-provider acceptance (PR #328)

PR #328 adds an AI Module integration acceptance test that starts at
`ConfigurationService.Create` with a provider secret. It exercises Host-issued
reference creation, provisioning-scoped DEK wrapping, Envelope v1 persistence,
Host activation, configuration selection, credential resolution, and provider
execution through the executor.

The test asserts that the persisted payload is not plaintext, the provisioning
journal is empty after successful provisioning, and the provider receives the
expected decrypted credential. Its Host is an in-process contract test double;
it does not prove real Host-process behavior, Unix-socket peer authentication,
or cross-process deployment suitability. Keep M2.6 open until PR #328 CI and
the remaining supported deployment-profile acceptance evidence pass.
