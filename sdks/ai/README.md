# PRIDE AI SDK

The PRIDE AI SDK is the standardized, language-neutral gRPC communication boundary used by PRIDE AI Capabilities to request execution from the AI Module.

## Documentation

- [AI SDK Usage Guide](../DOCS/SDK%20Spesification/SDK%20AI/PRIDE%20AI%20SDK%20Usage%20Guide.md) — protocol usage, request/response structure, Go gRPC example, errors, context, and local development.
- [AI SDK Boundary Design](../DOCS/SDK%20Spesification/SDK%20AI/PRIDE%20AI%20SDK%20Boundary%20Design.md) — ownership, dependencies, request flow, configuration and credential boundaries.
- [AI SDK Specification](../../docs/04-Platform%20Specification%20Standard/SDK%20Specification/PRIDE%20AI%20SDK%20Specification.md) — stable architectural specification.
- [AI SDK Contract](../DOCS/SDK%20Spesification/SDK%20AI/PRIDE%20AI%20SDK%20Contract.md) — logical request/response contract.
- [AI SDK Protocol Specification](../DOCS/SDK%20Spesification/SDK%20AI/PRIDE%20AI%20SDK%20Protocol%20Specification.md) — gRPC/Protobuf protocol.
- [AI Module Specification](../../docs/04-Platform%20Specification%20Standard/Module%20Specification/PRIDE%20AI%20Module%20Specification.md) — stable AI Module responsibilities.
- [AI Contract Alignment](../../Modules/AI_Module/docs/contract-alignment.md) — implementation ownership, configuration/credential boundaries, and protocol source policy.
- [AI Capability Support Matrix](../../Modules/AI_Module/docs/capability-support-matrix.md) — evidence-based capability/provider support status.

## Canonical Protocol

The only editable AI Protobuf schema is `sdks/ai/proto/ai_sdk.proto`.

- Protobuf package: `pride.ai.v1`
- Canonical Go package option: `pride-ai-sdk/proto`
- gRPC service: `AIService`
- Current RPC: unary `Execute`

The AI Module keeps its own generated Go package under `Modules/AI_Module/proto`, but it does not maintain a second editable schema. Both generated outputs are produced from the canonical SDK schema by `sdks/ai/scripts/generate-proto.sh`. The Module generator mapping changes its Go import path to `pride-ai-module/proto`; it does not create a second protocol source.

The pinned generation toolchain is:
- `protoc v7.36.2`
- `protoc-gen-go v1.36.12`
- `protoc-gen-go-grpc v1.6.2`

The `AI SDK Protocol` GitHub Actions workflow runs Buf lint, regenerates both outputs, verifies generated-file drift, and runs `go test ./...` and `go vet ./...` in both Go modules. Generated files are derived artifacts and must never be edited manually.

## Current Scope

The current protocol exposes one unary execution RPC. Generation v1 defines `text.generate` using `TextGenerateInput` and `TextGenerateOutput`: one non-empty prompt produces one complete text response. It is stateless and non-streaming; it does not imply conversation history, structured output, tool calling, or multimodal support.

The AI SDK forwards requests. It does not own active AI Configuration resolution, credentials, provider selection, or provider/runtime implementations. The AI Module resolves the user's active configuration and credential references behind its own boundary. Raw credential material must never cross the public SDK contract.

## Runtime transport

The standalone SDK Server connects to the AI Module using mutual TLS (TLS 1.3 minimum) when PRIDE_AI_TRANSPORT_MODE=mtls. It loads the Module server CA bundle and its own client certificate/key from environment-provided file paths. The AI Module requires a client certificate issued by its configured dedicated trust bundle. Certificate issuance and rotation belong to the Host/platform identity boundary, not the SDK.

For local development only, both processes may explicitly use PRIDE_AI_TRANSPORT_MODE=insecure-local. The SDK Server rejects non-loopback listener addresses, and the downstream Module target must also be loopback. The AI Module executable applies the same restriction to its plaintext listener. An unset/unknown mode or missing/invalid mTLS files fails startup; no insecure fallback occurs.

The SDK Server ingress now uses the same explicit transport mode. In `mtls` mode it presents a TLS 1.3 server certificate, requires a client certificate from `PRIDE_AI_SDK_TLS_CLIENT_CA_FILE`, and authorizes only the exact SPIFFE URI configured by `PRIDE_AI_SDK_ALLOWED_CLIENT_SPIFFE_ID`. It may bind to a non-loopback interface only with this authenticated mTLS configuration. In `insecure-local` mode the listener remains loopback-only and uses plaintext for local development. Host certificate issuance and rotation remain owned by the future Host/platform identity boundary. See the [AI transport security profile](../../Modules/AI_Module/docs/transport-security.md) and [AI Module roadmap](../../Modules/AI_Module/roadmap.md) for the complete trust boundaries.

The standalone SDK Server handles `SIGINT` and `SIGTERM` by stopping acceptance of new RPCs and waiting for in-flight calls to finish. Graceful shutdown is bounded to five seconds; if active calls do not finish within that window, the server is force-stopped. The downstream AI Module connection is closed after server shutdown.


## gRPC health and readiness

Both the AI SDK Server and AI Module register the standard gRPC Health Checking service on the same listener and under the same transport-authentication boundary as their AI RPCs.

Use service name `pride.ai.v1.AIService` for execution readiness. The empty service name (`""`) reports process-level liveness.

- **AI SDK Server:** process liveness is SERVING while its gRPC process is running. AI execution readiness is SERVING only while the downstream AI Module gRPC channel is in connectivity state `READY`. Connecting, transient failure, and shutdown states report NOT_SERVING for `pride.ai.v1.AIService`.
- **AI Module:** execution readiness becomes SERVING after its runtime composition has opened configuration and encrypted credential storage, resolved an active configuration with a supported implementation, registered the provider adapter, and constructed the execution service. This does not validate the stored secret or probe the remote provider. This is composition readiness, not a live probe of the external Gemini API or local inference runtime.
- During graceful shutdown, health statuses transition to NOT_SERVING before the gRPC server stops.

A SERVING result does not guarantee that an external provider is currently reachable or that a particular request will succeed. Provider availability and request-level failures remain represented by the execution RPC. Health checks do not bypass mTLS or caller identity authorization.

## Transport resource bounds and request lifetime

The SDK Server and AI Module enforce the same gRPC message ceilings:

- Maximum inbound request message: **1 MiB**.
- Maximum outbound response message: **4 MiB**.
- Maximum received HTTP/2 metadata/header list: **16 KiB**.

Oversized messages and metadata are rejected by the transport; payloads are never truncated. The SDK Server's downstream client applies matching send/receive limits so it cannot accidentally exceed the Module's request boundary or reject a response that the Module is permitted to return.

These are **transport safety ceilings**, not user preferences. A future Host/Core configuration surface may let users choose lower effective request/response budgets and execution timeouts within the platform's supported ceilings. Raising the transport ceilings is an operator/deployment decision, not an unrestricted UI setting; it may require a server restart and a reviewed resource budget. Metadata/header limits remain a fixed security ceiling.

Execution deadlines are caller-controlled and are propagated through the SDK Server, AI Module, and provider context. The platform does not silently impose a global execution timeout or retry an execution. SDK consumers should attach a deadline to each request using their own workflow budget. Cancellation is propagated end-to-end; concrete providers must honor the supplied context so canceled work can stop promptly. Graceful server shutdown remains independently bounded.
