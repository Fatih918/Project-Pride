# AI Module Runtime

The standalone AI Module executable currently composes the persistent configuration and credential stores with the real Gemini provider.

## First-run configuration

Set the following environment variables before starting the executable:

| Variable | Required | Purpose |
|---|---:|---|
| `PRIDE_AI_MODULE_DB` | No | SQLite database path. Defaults to `pride-ai-module.db` in the working directory. |
| `PRIDE_AI_CREDENTIAL_ENCRYPTION_KEY` | Yes | Base64-encoded 32-byte AES-256 key used to encrypt credentials at rest. |
| `GEMINI_API_KEY` | First run only | API key used to create the initial Gemini credential when no active configuration exists. |
| `PRIDE_AI_GEMINI_MODEL` | First run only | Gemini model identifier stored in the initial configuration. |
| `PRIDE_AI_MODULE_ADDR` | No | gRPC listen address. Defaults to `127.0.0.1:50052`. |

Generate an encryption key with:

```sh
openssl rand -base64 32
```

Keep the encryption key separate from the SQLite database and back it up securely. Losing or rotating the key without a migration procedure makes existing encrypted credentials unreadable.

The first startup creates and selects a Gemini configuration only when the database has no active configuration. Later starts reuse the persisted active configuration and do not overwrite it from environment variables.

## Start

From the `Modules/AI_Module` directory:

```sh
go run ./pride-ai-module/cmd/ai-module
```

The runtime currently registers only the `gemini` implementation. A selected configuration referencing another implementation fails startup explicitly; there is no provider fallback.

## Transport limitation

The current Module gRPC server does not yet provide authenticated TLS. Its default listener is loopback-only. Do not override `PRIDE_AI_MODULE_ADDR` to expose it on a network interface until authenticated transport is implemented and configured.
