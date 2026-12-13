# Linux gRPC peer authentication and credential key service

The `credentialtransport` package provides server-only gRPC transport
credentials, per-RPC identity resolution, and the protobuf adapter for the
Host credential key service.

## Required server composition

A credential RPC server must use all of the following together:

- `grpc.Creds(credentialtransport.NewUnixPeerCredentials())`;
- `grpc.UnaryInterceptor(credentialtransport.UnaryServerInterceptor(registry))`;
- `grpc.StreamInterceptor(credentialtransport.StreamServerInterceptor(registry))`;
- a listener returned by `ipc.ListenCredentialSocket`.

Register `CredentialKeyServiceServer` only on this server. Never register it
on a public TCP listener or a gRPC server without both authentication
interceptors.

The transport captures kernel `SO_PEERCRED` and stable procfs evidence during
the server handshake. Every RPC re-resolves that evidence against the
Host-owned identity registry, then the interceptor inserts the resulting
principal into the request context. The adapter accepts no principal,
installation ID, workload ID, or registration ID from protobuf fields or
metadata.

## Protobuf generation

The canonical schema is
`contracts/pride/cryptography/v1/credential_key.proto`. From the repository root, run:

```sh
cd contracts && buf generate
```

Generated Go bindings are written under
`Host/credentialtransport/gen/pride/cryptography/v1`. The Host workflow
generates these bindings before compiling and testing the Host module.

## Adapter behavior

The adapter maps only the explicitly supported AI credential storage purpose
and AES-256-GCM suite. It copies transient DEK buffers before dispatch and
clears its mutable copies after use. KEK material is never part of the RPC
contract. gRPC errors expose stable generic messages, not internal errors or
key material.

Authorization remains mandatory in `credentialkeys.Service`. The adapter
does not create grants, infer ownership, persist grants, or expose grant and
revoke operations to workloads. Those remain trusted Host control-plane
responsibilities.
