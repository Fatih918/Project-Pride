# PRIDE AI SDK

The PRIDE AI SDK is the standardized gRPC communication boundary used by PRIDE AI Capabilities to request AI execution from the AI Module.

## Documentation

- [AI SDK Usage Guide](../DOCS/SDK%20Spesification/SDK%20AI/PRIDE%20AI%20SDK%20Usage%20Guide.md) — protocol usage, request/response structure, Go gRPC example, errors, context, and local development.
- [AI SDK Boundary Design](../DOCS/SDK%20Spesification/SDK%20AI/PRIDE%20AI%20SDK%20Boundary%20Design.md) — ownership, dependencies, request flow, configuration and credential boundaries.
- [AI SDK Specification](../../docs/04-Platform%20Specification%20Standard/SDK%20Specification/PRIDE%20AI%20SDK%20Specification.md) — stable architectural specification.
- [AI SDK Contract](../DOCS/SDK%20Spesification/SDK%20AI/PRIDE%20AI%20SDK%20Contract.md) — draft logical contract.
- [AI SDK Protocol Specification](../DOCS/SDK%20Spesification/SDK%20AI/PRIDE%20AI%20SDK%20Protocol%20Specification.md) — draft gRPC/Protobuf protocol specification.
- [AI Module Specification](../../docs/04-Platform%20Specification%20Standard/Module%20Specification/PRIDE%20AI%20Module%20Specification.md) — stable AI Module responsibilities.
- [AI Contract Alignment](../../Modules/AI_Module/docs/contract-alignment.md) — implementation ownership, configuration/credential boundaries, and protocol source policy.
- [AI Capability Support Matrix](../../Modules/AI_Module/docs/capability-support-matrix.md) — evidence-based capability/provider support status.

## Canonical Protocol

The canonical editable wire schema is `proto/ai_sdk.proto` in this SDK module:

- Protobuf package: `pride.ai.v1`
- Go package: `pride-ai-sdk/proto`
- gRPC service: `AIService`
- Current RPC: `Execute`

The AI Module must consume generated bindings reproducibly from this canonical schema. Its current local schema copy is transitional and must not be independently edited. Generated Go bindings are derived artifacts; do not edit them manually.

CI drift detection and the exact generation toolchain/command remain follow-up work tracked by the AI Module roadmap. Until that work is complete, changes to the wire contract must be reviewed against both checked-in schema copies.

## Current Scope

The current protocol exposes one unary execution RPC. The AI SDK forwards requests to the AI Module; it does not own active AI Configuration resolution, credentials, provider selection, or provider/runtime implementations.

The AI Module resolves the user's active configuration and credential references behind its own boundary. The SDK contract must never transport raw credential material.

See the usage and boundary documents for current implementation limitations and the known draft-document alignment items.
