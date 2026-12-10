# PRIDE Host Workload Identity Provisioning Contract v1

**Status:** Accepted  
**Contract version:** `pride.identity.v1`  
**Date:** 2026-12-10  
**Owner:** Canonical PRIDE Host  
**Related:** ADR-015 — Single Host Platform Composition Architecture; ADR-016 — Host-Owned Workload Identity and Credential Lifecycle

This document defines the first versioned workload-facing API contract for Host-managed identity. It is a protocol contract, not a Host implementation or a decision to adopt a particular CA product.

## 1. Purpose and scope

The contract allows a Host-managed workload to obtain and renew a short-lived X.509 workload certificate, retrieve its assigned trust bundle, and observe identity lifecycle events.

The Host is the only authority that maps an authenticated process instance to a logical workload identity. A caller cannot choose its SPIFFE ID, trust domain, certificate subject, or authorization role.

The v1 contract covers:
- Host-authenticated workload registration lookup.
- CSR-based credential issuance and renewal.
- Workload-scoped trust-bundle retrieval.
- Workload-scoped lifecycle event delivery.
- Stable protocol errors and compatibility rules.

It does not define:
- CA implementation, issuer topology, HSM/KMS, or SPIRE adoption.
- Administrative identity registration APIs.
- Core authorization policy or user permissions.
- Remote workload federation or public network identity provisioning.
- Plugin runtime identity assignment, which retains its existing dedicated contracts until explicitly integrated.
- A Host executable, module topology, or production deployment profile.

## 2. Canonical schema and wire identity

The canonical schema is `contracts/pride/identity/v1/identity.proto`.

- Protobuf package: `pride.identity.v1`
- Service: `WorkloadIdentityService`
- Contract major version: `v1`
- RPC semantics: unary acquisition, renewal and trust-bundle retrieval; server-streaming lifecycle events.

The schema is language-neutral. Generated language bindings are derived artifacts and MUST NOT be edited manually. The contract does not require the Host itself to be written in Go.

The service semantics are independent of the local IPC adapter. Production v1 MUST expose this API only through an authenticated local IPC endpoint. It MUST NOT expose workload credential provisioning on a public or general-purpose TCP listener. The Host may use a remote issuer internally; that does not make the workload-facing API remote.

## 3. Trust and caller authentication

Before dispatching any RPC, the Host MUST authenticate the operating-system peer and resolve it to a Host-managed process instance.

The authentication result MUST be bound to a Host launch/registration record and MUST NOT rely on a caller-supplied PID, workload ID, SPIFFE ID, trust domain, or certificate subject alone. PID reuse and stale process handles MUST be considered. The exact mechanism is deployment-profile-specific.

Examples of mechanisms to evaluate per profile include:
- Linux: Unix-domain socket peer credentials combined with Host-owned process/cgroup launch evidence.
- Windows: named-pipe client impersonation and process-token validation.
- macOS: platform process/audit identity evidence for the connected peer.

These are implementation candidates, not a claim that all profiles are currently supported.

If the peer cannot be authenticated or mapped to an enabled workload registration, the Host MUST reject the request before contacting an issuer.

## 4. Identity assignment and CSR validation

The Host maintains the authoritative mapping:

`authenticated process instance → registered workload → logical SPIFFE identity → issuance policy`.

The caller MUST NOT send a desired workload ID, SPIFFE ID, trust domain, role, or arbitrary SAN list.

For acquisition and renewal:
1. The workload generates its private key locally.
2. The workload creates and signs a DER-encoded PKCS#10 CSR.
3. The Host validates the CSR signature and public key against its algorithm/strength policy.
4. The Host derives the workload identity from the authenticated peer and registration record.
5. The Host constructs the issued certificate subject and SAN itself. Subject/SAN values in the CSR are ignored for authorization and MUST NOT be copied as authoritative identity attributes.
6. The issuer signs a certificate containing only the identity and extensions permitted by the workload registration and issuance policy.

**Private keys MUST NOT cross the provisioning IPC boundary.** The private key remains in the workload process or an explicitly authorized OS key facility. The Host receives only the CSR/public key and returns the signed certificate chain.

A CSR whose signature is invalid, whose public key is disallowed, or whose size exceeds the configured limit MUST be rejected before issuance.

## 5. RPC behavior

### 5.1 AcquireWorkloadCredential

Input:
- A caller-generated UUID `request_id`, reused unchanged for retries.
- DER-encoded PKCS#10 CSR.
- Optional requested validity preference.

Behavior:
- The Host authenticates the peer and resolves its assigned workload identity.
- The Host enforces registration, issuance, rate, key, and validity policies.
- Requested validity is advisory only; Host policy is authoritative and may clamp or ignore it.
- Repeating the same request ID with the same authenticated workload and request content MUST be idempotent. Reusing the ID with different content MUST fail with `IDENTITY_ERROR_CODE_POLICY_REJECTED`.
- The returned credential is bound to the authenticated workload identity and CSR public key.

### 5.2 RenewWorkloadCredential

Input:
- A caller-generated UUID `request_id`.
- The Host-issued `credential_id` being renewed.
- A new DER-encoded CSR.
- Optional requested validity preference.

Behavior:
- The credential MUST belong to the authenticated workload identity.
- Revoked, unknown, or another workload's credential MUST NOT be renewed.
- A fresh key pair is recommended for every renewal/rotation.
- Renewal is idempotent under the same request ID and request content.
- Successful renewal creates a new credential instance; it does not silently mutate the old certificate.
- Revocation of the old credential is governed by Host policy and must be explicit.

### 5.3 GetTrustBundle

The request contains only the caller's last known bundle version. The Host derives the trust domain and permitted bundle from the authenticated workload registration.

- Version zero requests the complete current bundle.
- If the supplied version is current, `not_modified=true` and no anchors are returned.
- Otherwise the response contains the complete current set of DER-encoded trust anchors and its monotonically increasing version.
- The caller cannot request arbitrary trust domains or widen its trust roots.

### 5.4 WatchWorkloadEvents

The stream is scoped to the authenticated workload identity. Events have a monotonically increasing sequence for that identity and may indicate:
- Credential renewal due.
- Credential revoked.
- Trust bundle changed.
- Identity disabled.
- Identity policy changed.

Clients persist the last successfully processed sequence and resume from it after reconnect. The Host MUST document event-retention behavior. If the cursor is older than retained history, the server returns a stable out-of-range error and the client MUST fetch the current bundle with `GetTrustBundle` and, if it needs to re-establish credential state, call `AcquireWorkloadCredential` with a new request ID and CSR. Acquisition succeeds only while the authenticated workload registration remains enabled.

Events are hints to reconcile state, not a replacement for validating certificates on every new TLS handshake. An event stream disconnect MUST NOT cause a client to assume that a credential remains valid indefinitely.

## 6. Credential response requirements

The `AcquireWorkloadCredentialResponse.credential` and `RenewWorkloadCredentialResponse.credential` values use the shared `WorkloadCredential` message, which contains:
- Host-assigned SPIFFE URI.
- Opaque credential instance ID.
- Leaf certificate DER and ordered intermediate chain DER (leaf issuer first; trust anchors excluded).
- Monotonic credential generation for the logical workload identity.
- Not-before, not-after, and renew-after Unix timestamps.
- Trust-bundle version required to validate the credential.

The response MUST NOT contain a private key, provider API credential, bearer token, or reusable issuer secret.

The Host MUST issue a short-lived credential according to profile policy. The contract deliberately does not hardcode a universal TTL; policy must account for issuer availability, platform recovery behavior, and the acceptable revocation window. The returned `renew_after` MUST precede `not_after` by enough time for retry and controlled restart/reload.

## 7. Error model

RPC failures use canonical gRPC status codes. When supported, the status contains a typed `pride.identity.v1.IdentityErrorDetail` detail. The detail's stable enum code is the machine-readable contract; human-readable reason text is diagnostic and MUST NOT contain secrets.

| Condition | gRPC status | Identity error code |
|---|---|---|
| Peer missing/invalid | `UNAUTHENTICATED` | `UNAUTHENTICATED_WORKLOAD` |
| Peer has no active registration | `PERMISSION_DENIED` | `WORKLOAD_NOT_REGISTERED` |
| Identity/operation not permitted | `PERMISSION_DENIED` | `IDENTITY_NOT_AUTHORIZED` |
| Invalid CSR or CSR signature | `INVALID_ARGUMENT` | `INVALID_CSR` |
| Disallowed public-key algorithm/strength | `INVALID_ARGUMENT` | `KEY_ALGORITHM_NOT_ALLOWED` |
| Unknown credential | `NOT_FOUND` | `CREDENTIAL_NOT_FOUND` |
| Revoked credential | `FAILED_PRECONDITION` | `CREDENTIAL_REVOKED` |
| Expired credential | `FAILED_PRECONDITION` | `CREDENTIAL_EXPIRED` |
| Issuer unavailable | `UNAVAILABLE` | `ISSUER_UNAVAILABLE` |
| Trust bundle unavailable | `UNAVAILABLE` | `TRUST_BUNDLE_UNAVAILABLE` |
| Rate limit exceeded | `RESOURCE_EXHAUSTED` | `RATE_LIMITED` |
| Policy or idempotency conflict | `FAILED_PRECONDITION` | `POLICY_REJECTED` |
| Unsupported major protocol version | `UNIMPLEMENTED` | `UNSUPPORTED_PROTOCOL_VERSION` |
| Unexpected internal failure | `INTERNAL` | `INTERNAL` |

Clients MUST NOT retry non-retryable authorization, registration, malformed CSR, or revoked-credential errors. Retryable failures use bounded exponential backoff with jitter and honor `retry_after_seconds` when supplied. No failure may trigger plaintext transport fallback.

## 8. Local IPC and transport security

Production v1 MUST:
- Use a local IPC transport protected by OS access control and peer authentication.
- Bind the endpoint to the Host instance and active deployment profile.
- Reject remote network clients and unauthorized local users/processes.
- Apply message-size limits, request deadlines, concurrency limits, and per-workload rate limits.
- Protect endpoint creation, replacement, and cleanup against symlink/path substitution and stale endpoint reuse.
- Fail closed if peer authentication or endpoint ownership cannot be established.

The contract does not mandate Unix sockets, named pipes, gRPC transport adapters, or a specific IPC library for every OS. The protobuf service defines the language-neutral messages and RPC semantics; platform adapters must preserve those semantics and security invariants.

The Host-to-issuer connection is an internal Host responsibility and MUST use an independently authenticated, policy-approved transport.

## 9. Lifecycle and failure semantics

- **Host unavailable:** workloads cannot acquire/renew credentials; existing credentials remain usable only until their certificate validity and local trust policy permit. No extension of expiry is implied.
- **Issuer unavailable:** Host returns retryable `ISSUER_UNAVAILABLE`; no self-signed or fallback credential is minted.
- **Credential renewal failure:** workload retries within the remaining validity window; it MUST become unready before expiry if it cannot maintain a valid identity.
- **Trust-bundle rotation:** Host publishes a new version and event. Consumers fetch and validate the complete bundle, apply it atomically, then acknowledge progress through their event cursor. Old anchors may overlap only under explicit Host policy.
- **Revocation:** Host emits a revocation event and updates its authoritative state. Consumers stop using the revoked credential and acquire a replacement only if their registration remains enabled. Revocation propagation latency is a deployment-profile acceptance requirement.
- **Identity disabled:** all issuance/renewal requests fail closed; consumers stop accepting new authenticated traffic according to Host policy.
- **Process exit:** Host invalidates the process-instance binding. A replacement process must authenticate as a new instance; it cannot inherit an old process's authority merely by reusing its PID or workload label.

## 10. Versioning and compatibility

- The package path `pride.identity.v1` is the major-version boundary.
- Within v1, new fields may be added with new field numbers and backward-compatible defaults.
- Field numbers and enum values MUST never be reused.
- Existing field meaning, authorization semantics, and identity assignment behavior MUST NOT change incompatibly.
- Unknown protobuf fields MUST be tolerated.
- Breaking changes require a new major package (for example `pride.identity.v2`) and an explicit migration policy.
- Clients and Host MUST reject unsupported major versions rather than guessing or silently downgrading.

## 11. Required conformance tests before implementation is considered usable

The Host implementation and every client adapter MUST test at least:

1. Unauthenticated local peer is rejected before issuer access.
2. A process cannot choose or spoof another workload's SPIFFE ID.
3. PID reuse or stale process handles do not inherit a prior registration.
4. CSR subject/SAN spoofing does not alter the Host-assigned identity.
5. Invalid CSR signature and disallowed public key are rejected.
6. Private key bytes never appear in requests, responses, logs, or diagnostics.
7. Acquire and renew idempotency works; request ID content mismatch fails.
8. A credential belonging to another workload cannot be renewed.
9. Revoked and expired credentials cannot be renewed.
10. Issuer outage fails closed and returns a retryable error.
11. Trust bundle versions and event sequence resume correctly across reconnect.
12. Disabled identities cannot acquire or renew credentials.
13. Endpoint ACL/peer-auth checks are enforced for each supported OS profile.
14. Message limits, deadlines, rate limits, and cancellation are enforced.
15. Rotation never exposes a partially replaced certificate/key pair in the consumer.

No implementation may claim cross-platform support until the relevant platform-specific tests and operational evidence pass.

## 12. Explicit non-goals and deferred decisions

- No CA/issuer product selection.
- No mandatory SPIRE/SPIFFE Workload API dependency.
- No private-key transfer from Host to workload.
- No administrative issuance/revocation API in this workload-facing contract.
- No public TCP provisioning endpoint.
- No production Host or identity-helper implementation in this change.
- No direct modification to AI SDK/AI Module transport configuration yet; that adapter follows after Host implementation and its process-authentication model exist.

## 13. Acceptance state

This contract is the accepted normative v1 workload-facing protocol following PR #249. Acceptance establishes the wire contract and security invariants; it does not claim a Host runtime implementation. Implementation readiness additionally requires an accepted Host process-authentication design, deployment-profile acceptance, and real process/IPC conformance evidence; schema lint alone is not implementation evidence.
