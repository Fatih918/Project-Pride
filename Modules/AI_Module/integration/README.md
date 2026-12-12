# AI Module integration acceptance tests

The integration package verifies the public AI SDK server against the AI Module gRPC boundary.

Run from this module:

```sh
go test ./integration -run TestSDKServerToAIModuleGeminiAdapterE2E -v
```

The test builds and starts the actual AI SDK server executable, starts an AI Module gRPC server with an in-memory selected Gemini configuration, and invokes `text.generate` through the generated public gRPC client.

The Gemini adapter and provider-resolution/cache path are real. The provider returned by the test factory is deterministic and fake, so CI does not need a Gemini API key or network access to Google's API. This proves the SDK server → Module transport → configuration selection → Gemini adapter → provider contract path; it does **not** prove a live Gemini API request or production transport security.

The test creates a short-lived test CA and distinct server/client certificates, then verifies both authenticated boundaries: Host test client → SDK Server and SDK Server → AI Module. Both use TLS 1.3 mutual TLS with exact SPIFFE URI SAN authorization. The test reserves loopback ports dynamically and shuts down both server processes during cleanup.


## Live Ollama acceptance

The live Ollama test exercises the authenticated public SDK Server → AI Module → Ollama path against an actual local Ollama daemon and installed model. It is opt-in and is skipped during normal `go test ./...` runs.

Requirements:

- Ollama is running and reachable on a loopback address.
- The model configured for the test is already installed.
- Go is available to build the AI SDK Server subprocess.
- Run the command from the `Modules/AI_Module` Go module root.

PowerShell:

```powershell
$env:PRIDE_AI_RUN_LIVE_OLLAMA_E2E = "1"
$env:PRIDE_AI_LIVE_OLLAMA_MODEL = "qwen3:1.7b"
# Optional; defaults to http://127.0.0.1:11434
$env:PRIDE_AI_LIVE_OLLAMA_ENDPOINT = "http://127.0.0.1:11434"

go test ./integration -run '^TestSDKServerToAIModuleLiveOllamaE2E$' -count=1 -v
```

Before execution, the test checks `GET /api/tags` and fails with an explicit `ollama pull` instruction if the configured model is missing. It then sends one short `text.generate` request through the public SDK, verifies non-empty generated text, and checks provider/model metadata.

| Variable | Default | Purpose |
|---|---|---|
| `PRIDE_AI_RUN_LIVE_OLLAMA_E2E` | unset | Must be exactly `1` to enable the live test |
| `PRIDE_AI_LIVE_OLLAMA_MODEL` | `qwen3:1.7b` | Installed Ollama model tag |
| `PRIDE_AI_LIVE_OLLAMA_ENDPOINT` | `http://127.0.0.1:11434` | Local Ollama endpoint |

The test has a three-minute end-to-end deadline to accommodate CPU inference on lower-powered machines. It does not download models, modify the user's Ollama configuration, or require a Gemini credential. The test uses ephemeral test certificates and in-memory AI configuration; it does not alter the persistent AI Module database.

A passing result proves a real local Ollama inference request traversed the public SDK Server and AI Module. It does not prove provider support for capabilities other than `text.generate`, production Host certificate provisioning, or live Gemini/OpenAI behavior.


## OpenAI Responses API E2E

`TestSDKServerToAIModuleOpenAIResponsesE2E` runs as part of the normal integration suite. It starts a local HTTP test server that emulates the OpenAI Responses API, configures an in-memory OpenAI configuration and credential, then executes `text.generate` through the public SDK Server and AI Module using the authenticated mTLS boundaries.

The test verifies:
- Bearer credential is resolved from the AI Module credential boundary and sent to the provider.
- Selected model and prompt map to the Responses API request.
- Responses API `output_text` maps to canonical `TextGenerateOutput`.
- Provider/model metadata returns through the public SDK.
- No OpenAI API key, network access to OpenAI, or paid API usage is required.
## Recorded live acceptance evidence

The opt-in test was executed successfully against the developer's local Ollama runtime on 2026-12-12.

| Field | Result |
|---|---|
| Test | `TestSDKServerToAIModuleLiveOllamaE2E` |
| Result | PASS |
| Endpoint | `http://127.0.0.1:11434` |
| Model | `qwen3:1.7b` |
| Duration | 110.48 seconds |
| Generated output | 122 characters |
| Provider metadata | `ollama` |
| Model metadata | `qwen3:1.7b` |
| Execution path | Public AI SDK Server → AI Module → concrete Ollama provider → local Ollama daemon |

This is live evidence for the tested `text.generate` path and local configuration only. It is not evidence for other models, other Ollama deployments, other capabilities, live Gemini/OpenAI, or full AI Module production readiness.
