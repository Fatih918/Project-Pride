# Linux gRPC peer authentication for Host credential IPC

The `credentialtransport` package provides server-only gRPC transport
credentials and unary/stream interceptors for the Linux Host credential
lifecycle.

## Required server composition

A credential RPC server must use all of the following together:

- `grpc.Creds(credentialtransport.NewUnixPeerCredentials())`;
- `grpc.UnaryInterceptor(credentialtransport.UnaryServerInterceptor(registry))`;
- `grpc.StreamInterceptor(credentialtransport.StreamServerInterceptor(registry))`;
- a listener returned by `ipc.ListenCredentialSocket`.

Transport credentials reject non-Unix connections and capture peer identity
from kernel `SO_PEERCRED` plus stable procfs evidence during the server
handshake. gRPC peer AuthInfo contains this evidence, not caller-supplied data.

Every unary or streaming RPC re-resolves the evidence against the Host-owned
identity registry. Revocation therefore takes effect on an already-open
connection. The interceptor places the resolved `credentialkeys.Principal`
in the RPC context. Service adapters must retrieve it with
`PrincipalFromContext` and reject a missing principal.

## Constraints

- Credentials are server-only. Workload clients connect through the Unix
  socket; the server authenticates the actual peer with `SO_PEERCRED`.
- No alternate listener, TLS downgrade, public TCP endpoint, or
  unauthenticated loopback fallback is permitted.
- Never derive a principal from RPC fields or gRPC metadata.
- Do not register credential RPC handlers without both interceptors.
- The identity registry is process-local; after Host restart, registrations
  must be re-established from fresh trusted launcher evidence.
- This package does not register CredentialKeyService handlers, map protobuf
  requests, authorize credential refs, persist grants, or expose a production
  endpoint. It is an authentication transport layer only.

The deployment target remains the Linux systemd Host profile. No Windows,
macOS, or desktop profile readiness is implied.
