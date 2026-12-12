# AI Capability Support Matrix

**Reviewed:** 2026-12-12  
**Scope:** Stable AI Capability Specification v3.1.0, AI SDK Protobuf contract, and inspected AI Module provider implementations.

This matrix separates a capability being specified from an operation being represented in the wire protocol and from a provider being proven to execute it.

The shared adapter error-normalization layer for Gemini, Ollama, and OpenAI is merged in PR #261 (merge CI passed). PR #264 adds provider-level stable invalid-input/unsupported-capability classification and a shared Generation v1 conformance suite. AI SDK Protocol CI #77 passed all 14 steps, including AI Module tests and vet. This establishes provider contract-test evidence, not live verification. See [Provider Conformance](provider-conformance.md).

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
| Generation | Yes — Generation v1 maps `text.generate` to `TextGenerateInput/Output` | Gemini, Ollama, and OpenAI implement `text.generate` | Ollama: public SDK Server → AI Module → concrete provider deterministic E2E (PR #256, CI #53) and live local runtime E2E (PR #257, CI #56). OpenAI: public SDK Server → AI Module → concrete Responses API provider deterministic E2E using a local HTTP test server (PR #259, PR-head CI #63, merge CI #64) | Ollama: live `qwen3:1.7b` acceptance passed locally on 2026-12-12 (110.48s, 122 generated characters). Gemini: live execution not yet verified. OpenAI: live API test is opt-in and was not run | Contract defined and shared provider contract suite passed for Gemini, Ollama, and OpenAI (PR #264, CI #77); Ollama `text.generate` is live-verified for the tested local configuration; OpenAI has deterministic SDK-to-provider E2E but no live API evidence; Gemini live verification remains open |
| Vision | No | No | No evidence | No evidence | Not supported |
| Audio | No | No | No evidence | No evidence | Not supported |
| Embedding | No | No | No evidence | No evidence | Not supported |
| Structured Output | No | No | No evidence | No evidence | Not supported |
| Tool Calling | No | No | No evidence | No evidence | Not supported |
| Streaming | No streaming RPC; current Execute is unary | No streaming operation evidence | No evidence | No evidence | Not supported |

## Important distinction: `text.generate`

The current Protobuf schema defines `TextGenerateInput` and `TextGenerateOutput`, while the Gemini implementation recognizes the operation identifier `text.generate`.

The AI Capability Specification v3.1.0 now defines Generation v1 as a narrow single-turn text-generation contract and maps its stable capability identifier to `text.generate`. The wire messages remain `TextGenerateInput` and `TextGenerateOutput` in `pride.ai.v1`.

The contract is deliberately narrow: one non-empty prompt produces one complete text response. It does not imply conversation history, streaming, structured output, tool calling, multimodal input, or portable sampling controls. See [Generation v1 Contract](generation-v1-contract.md).

A generic `Execute` RPC accepting an arbitrary capability string still does not mean every capability is implemented. The stable mapping establishes semantics; it does not substitute for provider and SDK-to-Module evidence.

## First supported baseline target

The first AI production baseline should target one narrowly scoped, versioned text-generation contract, implemented through:

- at least one concrete remote provider (Gemini and OpenAI implementations exist; live verification status is tracked separately);
- one real local runtime (Ollama);
- the same public SDK-to-Module request path;
- explicit unsupported-capability errors;
- no silent provider or configuration fallback.

The Generation v1 mapping is now defined. The shared provider conformance suite passed for Gemini, Ollama, and OpenAI (PR #264, AI SDK Protocol CI #77). The first production baseline has live SDK-to-Module evidence for Ollama `text.generate` on the tested local setup. Gemini still requires live SDK-to-Module evidence, and provider conformance must pass before the baseline is advertised as production-supported.

## Evidence policy

A row may advance only when the corresponding evidence is committed:

- schema and semantic validation tests for protocol representation;
- deterministic provider tests for concrete operation behavior;
- SDK → Module → provider integration tests for end-to-end verification;
- explicitly enabled live tests and recorded run evidence for live verification.

Do not use adapter-only tests, fake providers, echo harnesses, or skipped live tests to claim provider/capability support.
