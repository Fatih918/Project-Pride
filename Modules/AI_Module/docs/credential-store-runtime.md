# AI Module credential store runtime configuration

The AI Module executable uses the Host-owned key service for credential encryption by default.

## Host-backed mode (default)

Configure these environment variables:

- `PRIDE_AI_CREDENTIAL_KEY_PROVIDER=host` (optional; this is the default)
- `PRIDE_HOST_CREDENTIAL_KEY_SOCKET`: absolute path to the Host credential-key Unix socket.
- `PRIDE_HOST_CREDENTIAL_KEY_UID`: expected Host process UID, as an unsigned 32-bit decimal integer.
- `PRIDE_HOST_CREDENTIAL_KEY_GID`: expected Host process GID, as an unsigned 32-bit decimal integer.

The AI Module connects during startup. The client verifies the connected peer with Linux `SO_PEERCRED` before issuing RPCs. Missing configuration, an unavailable socket, or a mismatched Host identity fails startup. The AI Module does not receive a KEK and does not fall back to an environment-supplied key.

The Host-backed factory uses Envelope v1. Before serving requests, it scans existing credential records and rejects any record that is not a valid Envelope v1 encoding. This is a format preflight, not a decryption or key-availability check. Existing legacy AES-GCM records therefore require a separately reviewed, explicit migration before switching that database to Host-backed mode. The credential package now contains a resumable, compare-and-swap migration engine, but there is not yet a trusted operator command or Host ownership-adoption workflow. Do not run it against production data until the Host has established active authorization for every credential reference. No automatic migration is performed.

## Explicit legacy compatibility mode

Set `PRIDE_AI_CREDENTIAL_KEY_PROVIDER=legacy` to select the legacy AES-GCM store and `PRIDE_AI_CREDENTIAL_ENCRYPTION_KEY` as its base64-encoded 32-byte key.

This mode exists only for controlled compatibility and migration workflows. It is not a fallback: selecting Host mode never reads the legacy environment key, and Host connection or envelope validation failures stop startup.

## Platform support

The current peer-authenticated Host key client is Linux-only. Other platforms fail closed until their native local IPC and peer-authentication implementations are available.
