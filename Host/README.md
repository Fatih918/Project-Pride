# Host Credential Key Service Runtime

The `credentialkeys` package implements the cryptographic application logic for CredentialKeyService v1. It is deliberately not a network or IPC server.

## Security boundary

The service requires both a KEK store and an authorization implementation at construction. Every Wrap and Unwrap operation authorizes the authenticated workload principal, purpose, and credential reference before accessing key material.

The `Principal` value must be populated only by a trusted Host IPC adapter after authenticating the actual operating-system peer and resolving it to an active Host-owned registration. It must never be populated from caller-supplied RPC identity fields. Until that IPC adapter exists, this package is not a remotely or locally exposed production service.

## Cryptographic behavior

- Wrap accepts only purpose `AI_CREDENTIAL_STORAGE`, envelope version 1, AES-256-GCM suite 1, and an exactly 32-byte DEK.
- Host selects the active 32-byte KEK from `keystore.Store`; callers cannot choose a wrapping key.
- Host generates a fresh 12-byte nonce using `crypto/rand`.
- Wrapped output is exactly 48 bytes (32-byte DEK plus 16-byte GCM tag).
- Unwrap accepts a retained key ID, validates nonce and ciphertext lengths, and returns exactly 32 bytes only after AEAD authentication succeeds.
- AAD is byte-for-byte compatible with the v1 contract: domain separator, NUL, version, suite, uint16 big-endian key ID length and bytes, then uint16 big-endian credential reference length and UTF-8 bytes.
- Credential reference and key ID are authenticated. Substitution causes authentication failure.
- KEK buffers returned by the store are cleared after each operation. The returned DEK is transient and its caller must clear it after payload encryption/decryption.

## Error behavior

Invalid request shapes and unsupported purpose/version/suite fail closed. Authorization failure is distinct from missing/unavailable key material and AEAD authentication failure. No fallback key or alternate algorithm is selected.

## Not implemented by this package

- OS peer authentication or workload registration resolution.
- Unix-domain socket/gRPC transport and protobuf server adapter.
- Rate limiting, audit persistence, operational metrics.
- KEK provisioning, backup, recovery, or retirement.
- Credential envelope migration or production AI Module integration.

These are separate acceptance gates. Unit tests for this package do not prove IPC identity or deployment security.
