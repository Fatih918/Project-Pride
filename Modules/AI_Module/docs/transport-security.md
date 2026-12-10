# AI SDK ↔ AI Module Transport Security

**Status:** Both SDK-to-Module and Host-to-SDK ingress use TLS 1.3 mTLS with exact SPIFFE URI SAN authorization. Host certificate provisioning/rotation remains open.

## 1. Trust boundary

The SDK Server is the only downstream client of the AI Module gRPC endpoint in the current composition. The AI Module must authenticate that client and the SDK Server must authenticate the Module.

The production profile uses mutual TLS (mTLS) on both process boundaries:

- TLS 1.3 minimum.
- AI Module presents its server certificate.
- SDK Server validates the Module certificate against a configured CA bundle and presents its client certificate.
- AI Module requires and validates a client certificate against a dedicated client CA bundle.
- After chain validation, AI Module requires an exact URI SAN match against `PRIDE_AI_MODULE_ALLOWED_CLIENT_SPIFFE_ID`; trust-chain membership alone does not authorize a caller.
- The trust bundle must be scoped to certificates issued for the AI SDK service identity. Do not reuse a broad machine or public CA bundle as the Module client trust root.
- The SDK Server requires a client certificate from its configured caller CA and authorizes an exact Host/platform SPIFFE URI SAN.
- Raw AI provider credentials remain exclusively inside the AI Module and never enter transport identity configuration.

Certificate issuance, trust-root lifecycle, rotation, identity assignment, and file permissions belong to the future Host/platform identity provisioning boundary. The SDK and AI Module load provisioned files; they do not mint identities or silently create a trust root.

## 2. Explicit transport modes

Both processes read PRIDE_AI_TRANSPORT_MODE.

| Mode | Behavior | Constraints |
|---|---|---|
| mtls | TLS 1.3 mTLS on SDK Server → AI Module and Host/platform caller → SDK Server | Both sides require their server/client certificate material, dedicated client CA bundles, and exact authorized SPIFFE URI SANs. Missing or invalid material fails startup. |
| insecure-local | Plaintext gRPC for development and deterministic tests | SDK listener, AI Module listener, and SDK → Module target must be loopback-only. |

An unset or unknown mode fails startup. There is no automatic downgrade or fallback from mTLS to plaintext.

### AI Module environment

- PRIDE_AI_MODULE_TLS_CERT_FILE: Module server certificate PEM.
- PRIDE_AI_MODULE_TLS_KEY_FILE: matching private key PEM.
- PRIDE_AI_MODULE_TLS_CLIENT_CA_FILE: dedicated CA bundle used to verify SDK client certificates.
- PRIDE_AI_MODULE_ALLOWED_CLIENT_SPIFFE_ID: exact authorized SDK service identity, for example `spiffe://pride.local/service/ai-sdk-server`.
- PRIDE_AI_MODULE_ADDR: Module listen address. In insecure-local mode it must be loopback.

### AI SDK Server environment

- PRIDE_AI_MODULE_TLS_CA_FILE: CA bundle used to verify the Module server certificate.
- PRIDE_AI_MODULE_TLS_CLIENT_CERT_FILE: SDK client certificate PEM.
- PRIDE_AI_MODULE_TLS_CLIENT_KEY_FILE: matching private key PEM.
- PRIDE_AI_MODULE_ADDR: Module address. In mTLS mode, the target hostname must match a DNS/IP SAN on the Module certificate.
- PRIDE_AI_SDK_ADDR: SDK Server listen address. Non-loopback binding is permitted only in mTLS mode.
- PRIDE_AI_SDK_TLS_CERT_FILE: SDK Server ingress certificate PEM.
- PRIDE_AI_SDK_TLS_KEY_FILE: matching SDK Server private key PEM.
- PRIDE_AI_SDK_TLS_CLIENT_CA_FILE: dedicated CA bundle used to verify Host/platform caller certificates.
- PRIDE_AI_SDK_ALLOWED_CLIENT_SPIFFE_ID: exact authorized caller identity, for example `spiffe://pride.local/service/pride-host`.

The SDK Server ingress is authenticated in mTLS mode. It requires a trusted caller certificate and exact SPIFFE URI SAN match. In explicit insecure-local mode it has no TLS credentials and must bind to a loopback IP literal.

## 3. Local development

Set PRIDE_AI_TRANSPORT_MODE=insecure-local for both executables. Keep PRIDE_AI_MODULE_ADDR, PRIDE_AI_SDK_ADDR, and both listener addresses on loopback. Do not expose either plaintext listener to a LAN or public network.

The in-process Module server constructor without transport credentials is retained for unit/integration test composition. The standalone executable does not use that constructor directly; it requires an explicit transport mode.

## 4. Current limitations

- Host-owned certificate provisioning and rotation are not implemented.
- The Module requires both a trusted client certificate chain and an exact configured SPIFFE URI SAN. Host-owned certificate issuance, identity lifecycle, and rotation are not implemented.
- SDK Server ingress authenticates callers with mTLS and an exact SPIFFE URI SAN in production mode; local plaintext development mode remains loopback-only.
- Health/readiness RPCs, payload/metadata limits, connection retry policy, and standardized deadline budgets remain separate M3 work.
- Unit tests verify TLS material loading and fail-closed behavior, and the SDK-to-Module E2E test performs a real mTLS handshake with ephemeral test certificates. These tests do not constitute a deployment PKI or certificate-rotation acceptance test.

## 5. Security invariants

1. Production network transport must use mTLS.
2. Plaintext is allowed only through an explicit development/test mode and loopback validation.
3. Missing or invalid TLS material must fail startup.
4. No automatic insecure fallback is permitted.
5. Provider API credentials must never be used as transport credentials.
6. The Host/platform identity layer must own certificate issuance, trust, identity assignment, and rotation.
7. A trusted CA chain alone is insufficient; both the AI Module and SDK Server authorize only their exact configured client SPIFFE URI SAN.
