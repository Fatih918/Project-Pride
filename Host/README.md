# Host Credential Key Service Runtime

The `credentialkeys` package implements the Host-owned CredentialKeyService v1 cryptographic application logic. It is deliberately not a network or IPC server.

## Security boundary

The service requires both a KEK store and an authorization implementation at construction. Every Wrap and Unwrap operation authorizes the authenticated workload principal, purpose, and credential reference before accessing key material.

The `Principal` value must be populated only by a trusted Host IPC adapter after authenticating the actual operating-system peer and resolving it to an active Host-owned registration. It must never be populated from caller-supplied RPC identity fields.

The Linux `ipc` package provides restricted Unix-domain socket creation and kernel/procfs peer-evidence capture. These are transport and identity primitives, not yet a connected gRPC service: no RPC is exposed until an adapter resolves peer evidence to an active registration and binds that principal to each request.

## Cryptographic behavior

- Wrap accepts only purpose `AI_CREDENTIAL_STORAGE`, envelope version 1, AES-256-GCM suite 1, and an exactly 32-byte DEK.
- Host selects the active 32-byte KEK from `keystore.Store`; callers cannot choose a wrapping key.
- Host generates a fresh 12-byte nonce using `crypto/rand`.
- Wrapped output is exactly 48 bytes (32-byte DEK plus 16-byte GCM tag).
- Unwrap accepts a retained key ID, validates nonce and ciphertext lengths, and returns exactly 32 bytes only after AEAD authentication succeeds.
- AAD authenticates the envelope version, suite, key ID, and exact credential reference.
- KEK buffers returned by the store are cleared after each operation. The returned DEK is transient and its caller must clear it after payload encryption/decryption.

## Authorization behavior

The Host authorization registry requires an explicit grant for the exact installation, workload, purpose, and credential reference. It does not infer ownership from the opaque `cred_<UUID>` identifier. Grant/revoke are Host-internal control-plane operations and must never be exposed to workload RPC callers. Grants are currently in-memory and fail closed after restart until rehydrated from a trusted ownership source.

## Not implemented by this package

- Trusted process launcher and live systemd/cgroup placement verification.
- Unix socket gRPC service adapter and per-RPC authenticated principal binding.
- Rate limiting, audit persistence, operational metrics.
- Durable authorization grant persistence/reconciliation.
- KEK provisioning, backup, recovery, or retirement.
- Credential envelope migration or production AI Module integration.

These are separate acceptance gates. Unit tests for these packages do not prove end-to-end deployment security.
