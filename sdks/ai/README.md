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

The current AI Module executable remains an integration echo harness, not a production runtime composition. Concrete provider coverage and production transport/composition gaps are tracked in the [AI Module roadmap](../../Modules/AI_Module/roadmap.md).
