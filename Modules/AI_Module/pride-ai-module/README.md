# AI Module Runtime

The standalone AI Module executable composes persistent configuration and encrypted credential stores with the real Gemini provider.

## First-run configuration

Set the following environment variables before starting the executable:

| Variable | Required | Purpose |
|---|---:|---|
| PRIDE_AI_MODULE_DB | No | SQLite database path. Defaults to pride-ai-module.db in the working directory. |
| PRIDE_AI_CREDENTIAL_ENCRYPTION_KEY | Yes | Base64-encoded 32-byte AES-256 key used to encrypt credentials at rest. |
| GEMINI_API_KEY | First run only | API key used to create the initial Gemini credential when no active configuration exists. |
| PRIDE_AI_GEMINI_MODEL | First run only | Gemini model identifier stored in the initial configuration. |
| PRIDE_AI_MODULE_ADDR | No | gRPC listen address. Defaults to 127.0.0.1:50052. |
| PRIDE_AI_TRANSPORT_MODE | Yes | mtls for authenticated production transport or insecure-local for loopback-only development. |

Generate an encryption key with:

```sh
openssl rand -base64 32
```

Keep the encryption key separate from the SQLite database and back it up securely. Losing or rotating the key without a migration procedure makes existing encrypted credentials unreadable.

The first startup creates and selects a Gemini configuration only when the database has no active configuration. Later starts reuse the persisted active configuration and do not overwrite it from environment variables.

## Transport security

Production mode requires mutual TLS (TLS 1.3 minimum) on the SDK Server → AI Module connection. The Host/platform identity layer is expected to provision certificates and trust bundles; the AI Module does not generate its own CA or issue service identities.

For mtls mode, configure:

| Variable | Purpose |
|---|---|
| PRIDE_AI_MODULE_TLS_CERT_FILE | AI Module server certificate PEM. |
| PRIDE_AI_MODULE_TLS_KEY_FILE | Matching private key PEM. |
| PRIDE_AI_MODULE_TLS_CLIENT_CA_FILE | Dedicated CA bundle used to verify SDK client certificates. |
| PRIDE_AI_MODULE_ALLOWED_CLIENT_SPIFFE_ID | Exact URI SAN identity authorized to call the Module, e.g. `spiffe://pride.local/service/ai-sdk-server`. |

The client CA bundle must be narrowly scoped to the AI SDK service identity. Do not use a general-purpose machine or public CA bundle. The SDK client must present a certificate signed by this trust root **and** contain the exact SPIFFE URI SAN configured in `PRIDE_AI_MODULE_ALLOWED_CLIENT_SPIFFE_ID`; a trusted chain without the expected service identity is rejected. The SDK client's server CA bundle must also validate the Module certificate. The configured Module address must match a DNS/IP SAN on that certificate.

The SDK Server ingress supports authenticated TLS 1.3 mTLS and exact Host caller SPIFFE URI authorization in production mode. Explicit insecure-local mode remains loopback-only. Host certificate issuance and rotation remain future Host/platform responsibilities.

For local development and deterministic tests, set PRIDE_AI_TRANSPORT_MODE=insecure-local in both processes. The Module listener, SDK listener, and SDK-to-Module target must all be loopback. The executable rejects plaintext binding to non-loopback interfaces. There is no automatic downgrade: an unset mode or missing/invalid mTLS files causes startup failure.

See [AI SDK ↔ AI Module Transport Security](../docs/transport-security.md) for the trust boundary, environment contract, and remaining limitations.

## Start

From the Modules/AI_Module directory:

```sh
PRIDE_AI_TRANSPORT_MODE=insecure-local go run ./pride-ai-module/cmd/ai-module
```

On Windows PowerShell:

```powershell
$env:PRIDE_AI_TRANSPORT_MODE = "insecure-local"
go run ./pride-ai-module/cmd/ai-module
```

The runtime currently registers only the gemini implementation. A selected configuration referencing another implementation fails startup explicitly; there is no provider fallback.


## Health and readiness

The AI Module exposes the standard gRPC Health Checking service on `PRIDE_AI_MODULE_ADDR`, protected by the same transport policy as the AI RPC.

- Check `pride.ai.v1.AIService` for execution readiness.
- Check the empty service name (`""`) for process-level liveness.
- The Module reports execution readiness after the SQLite configuration and encrypted credential stores are opened, the active configuration is resolved and its implementation is supported, the provider adapter is registered, and the execution service is composed. This does not prove that the referenced credential can be decrypted or that the remote provider accepts it.
- Readiness does not probe the remote provider API. A Gemini outage, invalid remote API key, rate limit, or unavailable local runtime can still cause an execution request to fail after the Module is composition-ready.
- The health service transitions to NOT_SERVING before graceful shutdown.

The SDK Server exposes the same health protocol. Its `pride.ai.v1.AIService` readiness additionally tracks whether the downstream AI Module gRPC channel is in the READY connectivity state.
