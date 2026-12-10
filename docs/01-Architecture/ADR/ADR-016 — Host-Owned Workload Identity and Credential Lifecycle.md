# ADR-016 — Host-Owned Workload Identity and Credential Lifecycle

**Status:** Proposed  
**Date:** 2026-12-10  
**Category:** Platform Security / Host Architecture  
**Decision ID:** ADR-016  
**Decision owner:** PRIDE project owner  
**Related:** ADR-015 — Single Host Platform Composition Architecture; AI Module transport security; AI SDK transport security

---

## 1. Context

The AI SDK and AI Module now enforce authenticated process boundaries in production transport mode:

- AI SDK Server → AI Module: TLS 1.3 mutual TLS and exact configured SDK SPIFFE URI SAN authorization.
- Host/platform caller → AI SDK Server: TLS 1.3 mutual TLS and exact configured Host caller SPIFFE URI SAN authorization.
- Explicit `insecure-local` mode remains restricted to loopback and is not an automatic fallback.

The SDK and Module currently consume certificate, private-key, and trust-bundle files through configuration. They do not issue identities, establish trust roots, assign service identities, rotate certificates, or own revocation policy.

The canonical PRIDE Host executable and composition root do not yet exist. Implementing PKI inside the AI SDK or AI Module would assign platform-wide authority to domain components and create a migration burden when Host composition is introduced.

PRIDE therefore needs a platform-level identity ownership contract before implementing a certificate authority, workload identity agent, or Host provisioning mechanism.

## 2. Decision

PRIDE SHALL make the canonical Host (or a narrowly scoped Host-owned identity subsystem) the authority responsible for workload identity provisioning and lifecycle coordination for platform-managed processes.

The Host-owned identity boundary MUST:

1. Assign a stable logical service identity to each managed workload.
2. Bind that identity to an authenticated workload/process instance before issuing or delivering credentials.
3. Establish which trust domain and trust roots apply to each deployment profile.
4. Provision short-lived workload credentials and the corresponding trust material to authorized consumers.
5. Coordinate renewal, rotation, revocation, and credential replacement.
6. Expose lifecycle and readiness evidence without exposing private key material to unrelated components.
7. Fail closed when identity, trust, or credential validity cannot be established.

This decision establishes ownership and required behavior. It does **not** select or mandate a specific CA product, SPIFFE/SPIRE deployment, certificate storage technology, or process-attestation implementation.

## 3. Ownership boundaries

### 3.1 Host / Host-owned identity subsystem

The Host owns:

- Workload identity namespace and assignment policy.
- Trust-domain configuration per deployment profile.
- Identity issuance authority or integration with an explicitly trusted external authority.
- Workload-to-identity binding and authorization of credential requests.
- Private-key generation or secure key delivery policy.
- Certificate issuance, renewal, rotation, revocation, and trust-bundle distribution.
- Credential file/IPC delivery permissions and cleanup.
- Identity readiness, expiry, renewal failure, and revocation status.
- Platform-specific integration required to authenticate the requesting workload.

A separate helper process MAY implement issuance or key-management functions when isolation or privilege separation requires it. Such a helper remains a Host-managed support process with a narrow authenticated contract; it is not a second Host or an independent platform authority.

### 3.2 SDKs

SDKs are credential consumers and transport clients/servers. They MUST:

- Consume credentials and trust material through a documented Host provisioning contract.
- Validate that required identity and trust configuration is present before exposing production listeners or dialing production endpoints.
- Authenticate peers and enforce the exact authorized service identity configured for that boundary.
- Surface expiry, handshake, and authorization failures without silently downgrading transport security.
- Support credential reload or controlled restart according to a documented lifecycle contract.

SDKs MUST NOT issue certificates, create trust roots, choose their own trust domain, mint service identities, or silently fall back to plaintext.

### 3.3 Modules

Modules own domain execution, not platform identity issuance. They MAY declare the identities they require and the peer identities they accept as part of their integration contract. They MUST NOT become independent platform CAs or provision credentials for unrelated workloads.

### 3.4 Core

Core owns platform authorization and policy decisions at the application/workflow level. Core may consume authenticated principal/workload identity as trusted context, but it does not own certificate issuance, key custody, or transport credential rotation.

## 4. Identity representation

The initial AI transport implementation uses SPIFFE URI SANs. PRIDE SHALL preserve URI-based workload identity as the initial interoperable representation unless a later ADR supersedes it.

The identity contract MUST distinguish:

- **Trust domain:** the platform/deployment identity namespace.
- **Workload identity:** stable logical identity for a service role, independent of a particular process instance or certificate.
- **Credential instance:** a time-bounded certificate/key pair representing that workload identity.
- **Peer authorization policy:** the exact identity or explicitly enumerated identities accepted by a transport boundary.

Example logical identities (illustrative, not a mandated naming registry):

- `spiffe://<trust-domain>/service/pride-host`
- `spiffe://<trust-domain>/service/ai-sdk-server`
- `spiffe://<trust-domain>/module/ai`

A certificate being signed by a trusted CA is necessary but not sufficient for authorization. Each boundary MUST validate the peer's exact expected identity or a deliberately scoped allowlist. Trust-chain verification and identity authorization are separate checks.

Identity assignment MUST be deterministic and governed. A process MUST NOT be allowed to claim an arbitrary privileged identity merely by requesting a certificate containing that URI.

## 5. Credential lifecycle contract

The Host-owned provisioning contract MUST define the following lifecycle:

1. **Request:** a managed workload requests credentials for its pre-assigned identity through an authenticated Host channel or protected bootstrap mechanism.
2. **Authenticate:** Host verifies the workload instance and its entitlement to the requested identity.
3. **Issue:** the trusted authority issues a short-lived credential bound to that identity.
4. **Deliver:** Host supplies the certificate, private key, and required trust bundle through a protected channel or tightly permissioned runtime files.
5. **Activate:** the consumer validates identity, key/certificate match, trust bundle, validity window, and peer policy before serving production traffic.
6. **Renew:** Host renews credentials before expiry and coordinates replacement without an avoidable service outage.
7. **Rotate:** consumers reload credentials atomically or undergo a controlled restart; partially updated certificate/key pairs MUST NOT be exposed.
8. **Revoke:** Host can invalidate compromised or retired credentials and distribute updated trust/revocation state according to the selected mechanism.
9. **Retire:** shutdown/uninstall removes ephemeral credentials and access paths according to recovery and audit policy.

The contract MUST specify behavior for expired credentials, unavailable issuer, failed renewal, revoked identity, malformed trust material, mismatched key/certificate, clock skew, and Host restart. Production behavior is fail-closed; any grace period must be explicit, bounded, and justified by policy.

## 6. Key custody and delivery

Private keys MUST be readable only by the intended workload identity and the minimum required Host provisioning authority.

The implementation MUST evaluate platform-appropriate delivery mechanisms, including protected files, inherited file descriptors, local authenticated IPC, or operating-system credential facilities. The choice may vary by deployment profile, but it MUST preserve the same identity and authorization semantics.

Requirements:

- No private key in source control, ordinary logs, diagnostics, SDK metadata, or public Module messages.
- No shared private key across unrelated workload identities.
- Atomic replacement of certificate/key material.
- Least-privilege filesystem ownership and permissions when files are used.
- Explicit cleanup and recovery behavior for stale credential material.
- Trust bundles are integrity-protected and versioned; they are not treated as secret private keys.
- Backup/restore policy MUST distinguish recoverable configuration from private key material that should be reissued.

## 7. Deployment profiles

The identity contract is platform-neutral. Its implementation may differ across Linux systemd, Linux desktop, Windows, macOS, and headless deployments.

A deployment profile MUST declare:

- Trust-domain source and issuer/authority integration.
- Workload authentication and identity-binding mechanism.
- Key generation and custody mechanism.
- Credential delivery and permissions.
- Renewal/rotation/reload behavior.
- Revocation and trust-bundle update behavior.
- Recovery behavior when Host or issuer is unavailable.

The Linux systemd root-Host privilege decision applies only to its accepted deployment profile. It MUST NOT be generalized to desktop or other operating systems. A privileged helper, where required, must expose only the narrow identity operations it owns.

## 8. Operational requirements and observability

The Host identity subsystem MUST provide non-secret operational state sufficient to determine:

- Workload identity assigned.
- Credential validity and expiry time.
- Last successful issuance/renewal.
- Next renewal deadline.
- Trust-bundle version.
- Renewal, reload, and revocation failures.
- Whether the workload may safely accept authenticated traffic.

Logs and metrics MUST NOT include private keys, bearer secrets, or full sensitive credential contents. Certificate fingerprints and public identity URIs may be recorded where operationally justified.

The Host MUST prevent a workload from becoming production-ready when its required identity is absent, expired, revoked, mismatched, or unauthorized.

## 9. Alternatives considered

### 9.1 Each SDK or Module owns its own CA

Rejected. It fragments trust, duplicates lifecycle logic, and gives domain components platform-wide authority.

### 9.2 Static long-lived certificates managed manually

Rejected as the platform default. It leaves identity assignment, rotation, revocation, and process binding outside the platform lifecycle and creates avoidable operational risk. Static certificates may remain a controlled development/test fixture.

### 9.3 Embed a complete PKI implementation directly in the Host executable

Not selected. Host owns the authority boundary, but the implementation may delegate issuance and key custody to a narrowly scoped helper or trusted external authority. The contract should not force a specific PKI implementation prematurely.

### 9.4 Adopt SPIFFE/SPIRE immediately as a mandatory runtime dependency

Deferred. SPIFFE URI SANs are retained as the current identity representation, but mandating SPIRE would introduce deployment and operational requirements before supported Host profiles and workload attestation mechanisms have been defined.

## 10. Consequences

Positive:

- One platform-owned identity lifecycle instead of per-Module trust authorities.
- SDKs and Modules remain portable credential consumers.
- Exact peer identity authorization remains consistent across process boundaries.
- Host composition can provision credentials before dependent services become ready.
- Future deployment profiles can vary key delivery without changing domain contracts.

Costs and constraints:

- Host implementation must include identity provisioning and lifecycle orchestration before production mTLS deployment can be considered operationally complete.
- Workload authentication/attestation and secure key custody require platform-specific engineering.
- Certificate renewal and trust-bundle rotation require explicit consumer reload/restart behavior and integration tests.
- Existing environment/file-based configuration remains a transitional bootstrap mechanism, not the final Host provisioning contract.

## 11. Implementation gates

The following work is required before claiming Host-managed identity lifecycle readiness:

- [ ] Define a versioned Host identity provisioning API/IPC contract.
- [ ] Define the workload identity registry and assignment policy.
- [ ] Define workload authentication/attestation for each supported deployment profile.
- [ ] Select an issuer/CA integration and trust-root lifecycle.
- [ ] Define private-key custody and credential delivery.
- [ ] Implement issuance, renewal, rotation, revocation, and trust-bundle update.
- [ ] Add consumer reload/controlled restart behavior to SDK and Module runtimes.
- [ ] Add negative tests for identity spoofing, unauthorized issuance, expiry, revocation, mismatched keys, and unavailable issuer.
- [ ] Add Host-level E2E tests across Host → SDK Server → AI Module.
- [ ] Document operational recovery and incident response.

## 12. Scope guardrails

This ADR does not authorize:

- A root-level placeholder Host executable or premature Host Go module.
- A CA implementation inside AI SDK or AI Module.
- Automatic fallback from mTLS to plaintext.
- Trusting any certificate solely because it chains to a configured CA.
- Reusing one identity or private key across unrelated workloads.
- A mandatory SPIRE dependency before deployment-profile requirements are evaluated.

The Host identity provisioning implementation MUST follow ADR-015's canonical Host ownership and repository module-topology constraints.
