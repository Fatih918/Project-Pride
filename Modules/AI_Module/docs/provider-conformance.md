# AI Provider Conformance — Generation v1

**Scope:** Concrete provider implementations for the stable `text.generate` capability.  
**CI evidence:** PR #264, AI SDK Protocol workflow run #77 passed all 14 steps, including the shared provider suite, AI Module tests, and vet.

## Shared suite

The reusable test suite lives at `implementation/conformance` and is invoked by the Gemini, Ollama, and OpenAI provider test packages. It runs the same provider-boundary cases against each implementation:

- A valid `TextGenerateInput` returns a non-empty `TextGenerateOutput`.
- Provider and selected model metadata are present and match the configured provider/model.
- Nil input, non-`Any` input, and an `Any` with the wrong protobuf type URL return `INVALID_REQUEST`.
- Empty and whitespace-only prompts return `INVALID_REQUEST`.
- Unsupported capability requests return `CAPABILITY_UNSUPPORTED`.
- An already-cancelled context is honored and remains discoverable as `context.Canceled`.
- Gemini additionally verifies cancellation and deadline propagation after the GenAI client has started an in-flight generation call (provider-specific deterministic tests).

Each case receives an isolated provider instance. Ollama and OpenAI use local HTTP test servers; Gemini uses a deterministic fake GenAI client. The suite never calls a live provider API and never incurs API usage charges.

## Provider-specific responsibilities

The shared suite checks portable Generation v1 semantics. Provider packages retain focused tests for provider-specific request mapping, HTTP/SDK status handling, deadlines and in-flight cancellation, malformed responses, response-size limits, and resource cleanup.

Provider adapters remain responsible for converting execution failures to the stable PRIDE error envelope and attaching the request ID. Provider implementations classify invalid input and unsupported capabilities before any provider request is issued.

## HTTP failure and retry behavior

The Ollama HTTP adapter maps HTTP 429 to `RATE_LIMIT`, request/gateway timeouts to `TIMEOUT_ERROR`, authentication/permission failures to their corresponding PRIDE codes, invalid requests to `INVALID_REQUEST`, missing models/endpoints to `CONFIGURATION_ERROR`, and server failures to `CONNECTION_ERROR`. Its deterministic status tests assert one outbound request per execution, including for HTTP 429; the adapter does not automatically retry rate-limited requests.

The OpenAI HTTP adapter has equivalent explicit HTTP 429 classification coverage. No provider-level retry loop is present in the inspected Ollama or OpenAI execution paths. The Gemini adapter pins `google.golang.org/genai` v1.71.0 and explicitly sets `HTTPRetryOptions.Attempts = 1` for the unary `Models.GenerateContent` path used by Generation v1.

Gemini now maps context cancellation/deadlines and SDK HTTP 408/504 errors to `TIMEOUT_ERROR`, HTTP 429 to `RATE_LIMIT`, and HTTP 5xx service failures to `CONNECTION_ERROR`. These mappings preserve the original error as an internal cause. Deterministic tests cover cancellation, deadline, and representative status classes. This does not establish behavior for other SDK APIs or future SDK versions.

## Evidence boundaries

Passing this suite is **provider contract-test evidence**, not live-provider evidence and not proof of the complete public SDK → AI Module → provider path.

Current separate evidence remains:

- Ollama: deterministic public SDK E2E and a recorded local live acceptance run for `qwen3:1.7b`.
- OpenAI: deterministic public SDK E2E against a local HTTP fake. Live API acceptance remains opt-in and may incur charges.
- Gemini: deterministic public SDK/Module fake-provider E2E. Live Gemini SDK → Module → provider acceptance remains open.

Do not promote the provider support matrix to production-supported solely because this shared suite passes.
