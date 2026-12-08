# AI Capability Support Matrix

**Reviewed:** 2026-12-08  
**Scope:** Stable AI Capability Specification v3.0.0, AI SDK Protobuf contract, and inspected AI Module provider implementations.

This matrix separates a capability being specified from an operation being represented in the wire protocol and from a provider being proven to execute it.

## Status definitions

- **Specified** — present in the stable AI Capability Specification.
- **Protocol represented** — the current SDK schema has an explicit request/response contract for it.
- **Concrete provider operation** — at least one real provider implementation contains the operation.
- **SDK-to-Module verified** — the operation has been exercised through the actual public SDK-to-Module path.
- **Live verified** — an opt-in test has executed against a real external provider/runtime. A skipped opt-in test is not evidence.

## Current matrix

| Stable capability | Protocol represented | Concrete provider operation | SDK-to-Module verified | Live verified | Current conclusion |
|---|---|---|---|---|---|
| Conversation | No capability-specific schema; generic Execute envelope only | No verified mapping | No evidence | No evidence | Not supported as a stable capability |
| Reasoning | No | No verified mapping | No evidence | No evidence | Not supported |
| Planning | No | No verified mapping | No evidence | No evidence | Not supported; workflow planning remains Core-owned |
| Generation | No stable capability ID/schema mapping; TextGenerateInput/Output exists as a protocol operation | Gemini implements `text.generate` | Existing integration harness is echo-based; no real provider E2E evidence | Live Gemini test is opt-in and was not run in this audit | Partial operation foundation; do not advertise stable Generation conformance |
| Vision | No | No | No evidence | No evidence | Not supported |
| Audio | No | No | No evidence | No evidence | Not supported |
| Embedding | No | No | No evidence | No evidence | Not supported |
| Structured Output | No | No | No evidence | No evidence | Not supported |
| Tool Calling | No | No | No evidence | No evidence | Not supported |
| Streaming | No streaming RPC; current Execute is unary | No streaming operation evidence | No evidence | No evidence | Not supported |

## Important distinction: `text.generate`

The current Protobuf schema defines `TextGenerateInput` and `TextGenerateOutput`, while the Gemini implementation recognizes the operation identifier `text.generate`.

The stable Capability Specification instead defines logical capabilities such as Conversation and Generation. It does not currently define the mapping between those logical capabilities and operation identifiers.

Therefore:

1. `text.generate` is treated as an existing protocol/provider operation, not proof that the stable Generation capability is fully implemented.
2. The operation must be mapped to a versioned capability contract before the platform advertises capability conformance.
3. Conversation must not be inferred from a prompt-only text-generation request; conversation turns, role semantics, and context behavior are not represented by the current TextGenerate schema.
4. A generic `Execute` RPC accepting an arbitrary capability string does not mean that capability is implemented.

## First supported baseline target

The first AI production baseline should target one narrowly scoped, versioned text-generation contract, implemented through:

- one real remote provider (Gemini reference implementation);
- one real local runtime (Ollama);
- the same public SDK-to-Module request path;
- explicit unsupported-capability errors;
- no silent provider or configuration fallback.

The exact mapping between the stable Generation capability and the existing `text.generate` operation must be resolved in the contract-alignment work before this baseline is marked supported.

## Evidence policy

A row may advance only when the corresponding evidence is committed:

- schema and semantic validation tests for protocol representation;
- deterministic provider tests for concrete operation behavior;
- SDK → Module → provider integration tests for end-to-end verification;
- explicitly enabled live tests and recorded run evidence for live verification.

Do not use adapter-only tests, fake providers, echo harnesses, or skipped live tests to claim provider/capability support.
