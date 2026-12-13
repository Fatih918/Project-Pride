# Host Credential Key Service Runtime

The `credentialkeys` package implements Host-owned CredentialKeyService v1 cryptographic operations. The `credentialtransport` package adapts the canonical protobuf contract to those operations and binds each RPC to a principal inserted by the authenticated Linux gRPC interceptors.

## Security boundary

The Linux gRPC adapter is implemented and covered by an end-to-end test using a restricted Unix socket, kernel peer evidence, the Host identity registry, authorization, and DEK wrap/unwrap. It is not yet part of a production Host composition or enabled as a deployed endpoint.

A credential RPC server must use the restricted listener, server-only Unix peer credentials, and both unary and stream identity interceptors documented in `Host/credentialtransport/README.md`. Never expose this service on public TCP or register it on an unauthenticated gRPC server.

The `Principal` value is populated only by the authenticated Host IPC adapter after resolving the actual OS peer to an active Host-owned registration. Caller-supplied protobuf fields and metadata are never authoritative.

## Cryptographic behavior

- Wrap accepts only purpose `AI_CREDENTIAL_STORAGE`, envelope version 1, AES-256-GCM suite 1, and an exactly 32-byte DEK.
- Host selects the active 32-byte KEK from `keystore.Store`; callers cannot choose a wrapping key.
- Host generates a fresh 12-byte nonce using `crypto/rand`.
- Wrapped output is exactly 48 bytes (32-byte DEK plus 16-byte GCM tag).
- Unwrap accepts a retained key ID, validates nonce and ciphertext lengths, and returns exactly 32 bytes only after AEAD authentication succeeds.
- AAD authenticates the envelope version, suite, key ID, and exact credential reference.
- KEK buffers returned by the store are cleared after each operation. The returned DEK is transient and its caller must clear it after payload encryption/decryption.

## Authorization behavior

The Host authorization registry currently remains in-memory and requires an explicit grant for the exact installation, workload, purpose, and credential reference. It does not infer ownership from the opaque `cred_<UUID>` identifier. Grant/revoke are Host-internal control-plane operations and must never be exposed to workload RPC callers. The new `credentialledger` package persists Host-owned ownership metadata separately from AI Module payload storage, but it is not yet wired into runtime authorization. Do not treat the ledger as active authorization until projection and reconciliation are implemented.

## Remaining acceptance gates

- Trusted process launcher and live systemd/cgroup placement verification.
- Durable authorization grant persistence/reconciliation from an authoritative Host-owned resource lifecycle.
- Rate limiting, durable audit persistence, and operational metrics.
- KEK provisioning, backup, recovery, and retirement.
- Credential envelope migration or production AI Module integration.
- Production Host composition and lifecycle wiring.

The Linux IPC and gRPC integration test proves the implemented local security path in the tested environment. It does not establish production deployment readiness or cross-platform support.
