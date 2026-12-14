# AI Module Credential Lifecycle Control Plane

This package exposes a private Host-to-Module control-plane API. It must be
registered only on the dedicated TLS 1.3 mTLS listener configured with the
exact Host SPIFFE identity allow-list. It is not part of the workload-facing
AI SDK.

## Payload verification

`VerifyCredentialPayload` verifies the exact credential reference against the
Module-owned persistent store and parses the Envelope v1 structure. It does
not decrypt the payload, unwrap its DEK, or modify Host ownership state.

This distinction is required during initial provisioning: the Host has not
activated the ownership grant yet, so normal DEK unwrap is not authorized.
Verification proves only that the payload is durably present and structurally
parseable. It does not prove the payload's cryptographic authenticity, secret
correctness, or historical ownership.

The operation fails closed when the configured store does not expose the
Envelope v1 verification contract. Legacy encryption must not be treated as
Envelope v1 or implicitly migrated.

## Deletion

`DeleteCredentialPayload` remains idempotent for Host recovery. It refuses to
delete credentials referenced by an AI configuration. The Module remains the
owner of payload storage and configuration-reference integrity.
