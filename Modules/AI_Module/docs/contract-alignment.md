# AI Contract and Architecture Alignment

**Status:** M0 decision record  
**Reviewed:** 2026-12-08  
**Applies to:** AI Capability, AI Configuration, AI Module, AI SDK specifications and the current AI SDK Protobuf contract.

## 1. Purpose

This document resolves implementation interpretation where the stable AI specifications, current Protobuf schema, and current AI Module implementation do not yet describe the same level of behavior.

It does not claim that missing runtime functionality has been implemented.

## 2. Canonical ownership boundaries

The following ownership is the implementation rule:

| Concern | Owner | Must not be owned by |
|---|---|---|
| Logical AI capability definitions and semantics | AI Capability contract | Provider adapters or SDK transport |
| Public request/response communication contract | AI SDK | Provider implementations |
| Active AI Configuration resolution | AI Module | AI SDK or provider adapter |
| Credential reference resolution and secret material | AI Module credential boundary | AI SDK or AI Capability |
| Provider/runtime selection according to the user's selected configuration | AI Module resolves; user owns the choice | Autonomous fallback logic |
| Provider-specific API translation | Concrete provider implementation | Core, AI Capability, or AI SDK |
| Workflow planning and orchestration | Core | AI Module |
| Persistent conversation/memory policy | Memory/platform domain | AI SDK |

### Request path

```text
AI Capability
    |
    v
AI SDK (stable request/response contract)
    |
    v
AI Module
    |-- resolve the user's active AI Configuration
    |-- resolve credential references inside the credential boundary
    |-- resolve the referenced implementation
    v
Concrete provider / local runtime adapter
    |
    v
External AI service or local runtime
```

The SDK transports the request. It does not load configuration, choose an implementation, resolve secrets, or access provider APIs.

The AI Module must honor the user's selected configuration. If that configuration is invalid, unavailable, or lacks the requested capability, execution fails with a standardized error. The Module must not silently select another configuration or provider.

## 3. Configuration and credential interpretation

The AI Configuration is a user-owned description of one implementation connection.

- The user creates, edits, enables, disables, deletes, and selects configurations.
- The AI Module resolves the active configuration for each execution according to the selection service.
- The implementation reference in that configuration identifies the implementation to resolve.
- Credential references may be stored with configuration state, but raw secret material is resolved only inside the AI Module's credential boundary.
- Raw credentials must never cross the public SDK contract or appear in request metadata, errors, logs, or diagnostics.

Any wording in the AI Configuration specification that says the SDK itself executes a configuration or temporarily accesses credentials is inconsistent with the AI SDK and AI Module ownership boundaries and must be corrected.

## 4. Capability taxonomy versus protocol operations

The stable AI Capability Specification v3.1.0 defines logical capabilities and a normative Generation v1 contract. The current Protobuf contract defines a generic Execute envelope and the typed text-generation request/response schema.

These are different abstraction levels:

- A logical capability describes the behavior a platform component may request.
- A protocol operation describes the typed request/response payload carried by the SDK.
- A provider operation translates that request into a vendor/runtime-specific call.

The Generation v1 contract now explicitly maps `text.generate` to the `TextGenerateInput/Output` messages. Its semantics are intentionally narrow: one non-empty prompt, one complete text response, no conversation history, and no streaming. See `docs/generation-v1-contract.md`.

This resolves the specification mapping but does not prove provider conformance. Gemini has a concrete implementation; real SDK-to-Module evidence and the Ollama implementation remain outstanding. The capability support matrix tracks those separate evidence levels.

Conversation must remain distinct: a prompt-only request is not sufficient to claim multi-turn conversation semantics.

## 5. Canonical Protobuf source and generated bindings

The canonical editable schema is:

`sdks/ai/proto/ai_sdk.proto`

The AI Module no longer maintains a second editable copy. Its generated Go bindings remain under `Modules/AI_Module/proto` to preserve the Module's internal package boundary, but they are generated from the canonical SDK schema.

Generation is configured by:

- `sdks/ai/buf.yaml` — Buf v2 module and lint policy.
- `sdks/ai/scripts/generate-proto.sh` — deterministic generation for both Go package destinations while preserving the `proto/ai_sdk.proto` source path.
- `.github/workflows/ai-sdk-proto.yml` — Buf lint, pinned `protoc v7.36.2`, pinned Go/gRPC generators, generation, generated-file drift check, tests, and vet for both Go modules.

The Module generation command overrides only the Go import path with a Protobuf generator `M` mapping. Both commands preserve the same source path, Protobuf package `pride.ai.v1`, compiler version, and generator versions; only the generated Go import path differs.

Policy:

1. Changes to the wire contract are authored only in the canonical SDK schema.
2. SDK and AI Module generated bindings are reproducible outputs from that source.
3. Different Go package import paths are generation configuration, not separate schema ownership.
4. Generated files must never be hand-edited.
5. CI regenerates both bindings and fails when checked-in generated output is stale.
6. The compiler and generators are pinned to `protoc v7.36.2`, `protoc-gen-go v1.36.12`, and `protoc-gen-go-grpc v1.6.2`.

The generation workflow and CI check are implemented and verified. PR #240 was merged after the `AI SDK Protocol` workflow passed Buf lint, regenerated both bindings, passed the generated-file drift check, and completed `go test ./...` plus `go vet ./...` in both Go modules.

## 6. Minimum supported provider/runtime baseline

The first production acceptance target is deliberately narrow:

- Remote: Gemini.
- Local runtime: Ollama.
- Baseline operation: a versioned text-generation contract mapped explicitly to the stable Generation capability.
- Both implementations must execute through the real SDK → AI Module → provider/runtime path.
- Both must pass the same capability conformance suite.
- Unsupported capability requests must fail explicitly.
- No automatic provider/configuration fallback is permitted.

OpenAI and additional local/remote runtimes remain separate provider milestones. A generic adapter is not a concrete provider.

## 7. Development versus production behavior

| Behavior | Development/test | Production |
|---|---|---|
| Echo implementation | Allowed only as an explicitly named test harness | Forbidden as an implicit or default provider |
| In-memory configuration/credential stores | Allowed as test fixtures | Persistent approved stores required |
| Hardcoded integration credentials | Test fixture only; never a real secret | Forbidden |
| Insecure gRPC transport | Explicit local-only opt-in | Forbidden |
| Listener binding | Local development address | Explicit deployment profile and protected listener |
| Provider selection | Explicit test configuration | User-selected persisted configuration |
| Missing provider/configuration | Fail test or startup validation | Fail closed; no silent fallback |

The current `cmd/ai-module` executable is an integration echo harness, not a production AI Module executable. Its current behavior must remain clearly labeled until production composition replaces it.

## 8. Required follow-up work

1. Correct the AI Configuration specification wording for Module-owned configuration/credential resolution.
2. [x] Map logical Generation capability to a versioned protocol operation, including input/output semantics and unsupported behavior (`docs/generation-v1-contract.md`).
3. Keep the capability support matrix current as implementation evidence is added.
4. [x] Add reproducible Protobuf generation and drift-check CI (PR #240; workflow passed).
5. Separate the echo integration harness from the eventual production Module composition.
6. Implement and verify Gemini and Ollama through the same public SDK-to-Module path.

## 9. Non-claims

This document does not claim:

- that any stable AI Capability is fully production-supported today;
- that the Gemini live API test has been executed;
- that Ollama has a concrete provider implementation;
- that Protobuf generation is already reproducible in CI;
- that the current standalone AI Module executable is production-ready.
