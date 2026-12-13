# Provisioning-scoped credential key operations

`ProvisioningService.WrapForProvisioning` is a separate, narrow path for the first DEK of an exact Host-assigned pending credential reference.

- The caller must be authenticated by the Host transport adapter; principal fields are not trusted from workload-supplied identity claims.
- The Host lifecycle coordinator validates the pending ownership tuple and one-time provisioning handle.
- The coordinator holds its serialization lock across durable operation-claim validation and the KEK wrapping callback. Activation, revocation, and recovery cannot race that check within the single-coordinator ownership model.
- A single operation ID and request fingerprint are durably bound to the provisioning attempt. An identical retry is allowed; changing the operation ID or request content is rejected.
- SQLite schema v3 stores only the operation ID and SHA-256 request fingerprint in addition to existing attempt metadata. It does not store the raw handle or DEK.
- The resulting wrapped DEK uses the existing Envelope v1 AES-256-GCM encoding and AAD.
- This service exposes no Unwrap operation. Normal Wrap and Unwrap continue to require the active authorization projection.

This is a Host-side contract, cryptographic service, and authenticated local RPC adapter foundation. The RPC is enabled only when the Host supplies the provisioning service during credential-key server construction. The production AI Module client, credential-store factory wiring, full Host composition, and startup provisioning workflow remain unimplemented.
