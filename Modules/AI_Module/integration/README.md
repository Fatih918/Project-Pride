# AI Module integration acceptance tests

The integration package verifies the public AI SDK server against the AI Module gRPC boundary.

Run from this module:

```sh
go test ./integration -run TestSDKServerToAIModuleGeminiAdapterE2E -v
```

The test builds and starts the actual AI SDK server executable, starts an AI Module gRPC server with an in-memory selected Gemini configuration, and invokes `text.generate` through the generated public gRPC client.

The Gemini adapter and provider-resolution/cache path are real. The provider returned by the test factory is deterministic and fake, so CI does not need a Gemini API key or network access to Google's API. This proves the SDK server → Module transport → configuration selection → Gemini adapter → provider contract path; it does **not** prove a live Gemini API request or production transport security.

The test creates a short-lived test CA and distinct server/client certificates, then verifies the actual SDK Server → AI Module connection using mutual TLS. The SDK Server's own inbound test client remains loopback plaintext because SDK ingress authentication is a separate, not-yet-implemented boundary. The test reserves loopback ports dynamically and shuts down both server processes during cleanup.
