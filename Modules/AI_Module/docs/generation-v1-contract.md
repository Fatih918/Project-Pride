# Generation v1 Contract

**Status:** Stable capability contract, version 1  
**Capability identifier:** `text.generate`  
**Protobuf package:** `pride.ai.v1`  
**Canonical schema:** `sdks/ai/proto/ai_sdk.proto`

## 1. Contract purpose

Generation v1 defines the smallest interoperable text-generation operation shared by remote providers and local inference runtimes. It deliberately standardizes observable behavior rather than provider-specific options.

## 2. Wire contract

### Request

`pride.ai.v1.TextGenerateInput`

| Field | Type | Required | Semantics |
|---|---|---:|---|
| `prompt` | `string` | Yes | Non-empty user-supplied instruction/input to generate text from |

### Response

`pride.ai.v1.TextGenerateOutput`

| Field | Type | Required | Semantics |
|---|---|---:|---|
| `text` | `string` | Yes | Complete generated text; empty output is treated as an invalid provider response for v1 |

The existing schema is intentionally retained. No wire fields or field numbers are changed by this contract clarification.

## 3. Semantics

1. One request represents one independent generation operation.
2. The request contains no conversation history or role-based message list.
3. The response is complete; streaming is not part of v1.
4. The model is selected through the user's active AI Configuration and implementation-specific connection parameters.
5. The request cannot override the selected configuration or inject raw credentials through metadata.
6. The AI Module resolves configuration, credential references, and provider implementation before dispatch.
7. Provider-specific options are not portable v1 behavior and must not be exposed as cross-provider guarantees.
8. Provider adapters must normalize successful output to `TextGenerateOutput`.

## 4. Validation and errors

- Missing or empty prompt: invalid request; do not call the provider.
- Missing/disabled/invalid selected configuration: standardized configuration error.
- Implementation does not support `text.generate`: standardized Capability Unsupported error.
- Provider unavailable or execution failure: standardized runtime/provider error.
- Nil, malformed, or empty generated output: invalid provider response; return a standardized execution error.
- All errors preserve request correlation where available.
- Error messages and metadata must not expose raw credentials, API keys, or other secret material.

The AI Module must fail closed. It must not switch to another configuration, provider, model, or capability automatically.

## 5. Conformance requirements

An implementation claiming Generation v1 conformance must:

- accept a valid `TextGenerateInput`;
- reject an empty prompt before provider invocation;
- produce a non-empty `TextGenerateOutput` for a successful generation;
- preserve request ID and capability identity through the SDK/Module boundary;
- return the standardized unsupported-capability error when it does not implement this capability;
- avoid leaking credential material in outputs, errors, or logs;
- pass the same shared conformance tests regardless of provider/runtime.

Adapter unit tests alone are not enough to claim platform-level conformance. The real SDK → AI Module → provider/runtime path must be tested.

## 6. Explicit non-goals

Generation v1 does not define:

- multi-turn conversation or chat roles;
- system/developer message arrays;
- streaming or partial output;
- JSON schema enforcement or structured output guarantees;
- tool/function calling;
- image, audio, or other multimodal input/output;
- portable temperature, top-p, token-limit, stop-sequence, or sampling controls;
- reasoning/planning guarantees;
- model fallback or automatic provider selection.

These features require explicit future contract evolution or separate capability contracts.

## 7. Protobuf compatibility

The canonical editable schema remains `sdks/ai/proto/ai_sdk.proto`. The Module-side schema copy is transitional and must not evolve independently.

- Never reuse a field number.
- Never change the meaning or wire type of an existing field.
- Add optional fields only when semantics and defaults are portable and documented.
- Use a new versioned contract/package when a breaking semantic change is unavoidable.
- Generated bindings must be reproducible from the canonical schema and checked for drift in CI.

## 8. Implementation status

The repository contains the v1 request/response messages and a Gemini provider implementation for `text.generate`. This document formalizes their intended stable meaning; it does not itself prove end-to-end conformance.

The local Ollama implementation, shared provider conformance suite, and verified SDK → Module → provider integration remain implementation work. See the [AI Capability Support Matrix](capability-support-matrix.md) and [AI Module roadmap](../roadmap.md).
