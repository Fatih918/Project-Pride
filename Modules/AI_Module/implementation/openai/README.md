# OpenAI provider

The OpenAI implementation maps PRIDE Generation v1 `text.generate` to the OpenAI Responses API.

## Contract mapping

- Request: `POST /v1/responses`
- Authentication: API key from the AI Module credential boundary, sent as an HTTP Bearer token.
- Model: selected AI Configuration connection parameter `model`.
- Input: canonical `TextGenerateInput.prompt` mapped to the Responses API `input` string.
- Output: concatenated `output_text` content from completed message output items, mapped to canonical `TextGenerateOutput.text`.
- Streaming, conversation state, tools, reasoning controls, and other capabilities are not enabled by this provider's Generation v1 implementation.

The provider uses the Responses API rather than the retired Assistants API. See the [Responses API create reference](https://platform.openai.com/docs/api-reference/responses/create) and [API quickstart](https://platform.openai.com/docs/quickstart).

## AI Configuration

Required:

| Field | Value |
|---|---|
| `ImplementationRef` | `openai` |
| `Type` | `remote` |
| Credential | OpenAI API key stored through the AI Module credential service |
| `ConnectionParameters.model` | Explicit model identifier |

Optional:

| Field | Default | Purpose |
|---|---|---|
| `ConnectionParameters.endpoint` | `https://api.openai.com` | API origin; HTTPS required except HTTP loopback endpoints for local testing |

The provider appends `/v1/responses` to the configured origin. It rejects URL userinfo, query strings, fragments, non-origin paths, and non-HTTPS remote endpoints. Redirects are disabled so the Authorization header is not forwarded to another origin.

## First-run executable bootstrap

When there is no active AI Configuration and `PRIDE_AI_IMPLEMENTATION=openai` is explicitly selected:

- `OPENAI_API_KEY` supplies the credential to the encrypted credential store.
- `PRIDE_AI_OPENAI_MODEL` supplies the required model.
- `PRIDE_AI_OPENAI_ENDPOINT` optionally supplies the API origin.

The bootstrap does not replace an existing active configuration. The encryption key required by the encrypted credential store remains configured through `PRIDE_AI_CREDENTIAL_ENCRYPTION_KEY`.

## Error and lifecycle behavior

- Authentication, permission, rate-limit, timeout, invalid-request, and service-unavailable responses map to standardized PRIDE AI error codes.
- Response bodies are bounded to 4 MiB.
- Caller cancellation and deadlines propagate through `http.NewRequestWithContext`; the provider does not retry requests.
- Redirects are not followed.
- The adapter creates a provider per execution and closes it after use; the provider clears its retained API-key byte slice on close.
- Error strings do not expose API response messages or credential values.

## Verification

- Unit tests use an HTTP test server and do not require an API key or paid API usage.
- A deterministic public SDK Server → AI Module → concrete OpenAI provider E2E test uses a local HTTP test server.
- Live API acceptance is opt-in and skipped by default:

```powershell
$env:PRIDE_AI_RUN_LIVE_OPENAI = "1"
$env:OPENAI_API_KEY = "<your API key>"
$env:PRIDE_AI_OPENAI_MODEL = "<model available to your account>"
go test ./implementation/openai -run '^TestRealProviderLiveAPI$' -count=1 -v
```

A live run can incur API charges. Do not run it unless the account owner explicitly intends to use paid API quota. No live OpenAI request is implied by CI success.
