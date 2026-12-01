# Plugin Bootstrap Control Protocol v2 Contract

**Contract:** PBC-0003  
**Version:** 1.0.0  
**Status:** Normative protocol contract — implementation and conformance verification pending  
**Related:** PLR-ADR-0008, PBC-0001, PBC-0002, PLR-ADR-0005, PLR-ADR-0007

## 1. Purpose and protocol boundary

PBC-0003 defines the versioned control protocol between the PRIDE Host and the trusted, host-distributed Plugin Bootstrap.

It is deliberately separate from `runtimeipc` protocol v1:

- **Runtime IPC v1** remains unchanged and retains its existing message types and consumers.
- **Bootstrap Control Protocol v2** is a new protocol spoken only by Host and trusted Bootstrap.
- Plugin payloads MUST NOT connect to, receive, or implement the Bootstrap control channel.
- The protocol provides control and observation; it is not a capability invocation protocol or a general RPC framework.

The protocol does not implement process containment, OS peer authentication, Core authorization, Bootstrap executable verification, or durable attachment persistence. Those remain independent mandatory controls.

## 2. Security and ownership model

- Host owns the endpoint, connection acceptance, OS peer authentication, fresh handshake challenge, session establishment, deadlines, authorization decision, and attachment persistence.
- Core remains the sole authority that authorizes Plugin activation.
- Bootstrap validates protocol state and immutable launch bindings. It does not interpret Plugin permission metadata, resolve permissions, validate policy on behalf of Core, or make authorization decisions.
- Bootstrap owns payload creation and supervision only after receiving an explicit Host activation command following current Core authorization.
- Plugin payload is hostile native code and receives no Bootstrap control connection, endpoint locator, challenge, session identifier, or control-channel descriptor.

A successful protocol exchange never substitutes for the PBC-0002 OS containment gate. If the current platform profile is unsupported, Host MUST NOT send an activation command.

## 3. Transport, framing, and limits

The protocol uses the existing host-created local IPC transports and peer-authentication boundary defined by the runtime IPC endpoint lifecycle contract. It MUST NOT introduce loopback TCP, a worker network listener, or a Plugin-selected endpoint.

The wire framing remains a four-byte unsigned big-endian payload length followed by one UTF-8 JSON object. The maximum payload is 65,536 bytes. Zero-length and oversized frames are rejected before allocation. Implementations MUST reject invalid UTF-8, malformed JSON, duplicate object keys, unknown fields, trailing JSON values, invalid message variants, and values exceeding field limits.

Protocol v2 uses a distinct envelope and message validation. Reusing the framing primitive does not make protocol v2 a version of the runtime IPC v1 message schema.

All reads and writes MUST have configured deadlines. The implementation MUST bound:
- frame bytes: 65,536;
- message identifier and operation identifier: 128 ASCII characters each;
- error code: 64 uppercase ASCII characters;
- status detail: fixed enum only, never arbitrary diagnostic text;
- heartbeat interval and missed-heartbeat threshold: explicit host policy, not peer-selected;
- reconnect grace period and operation deadlines: explicit host policy, not Plugin metadata.

No default timing values are implied by this contract. Production host configuration MUST supply and validate them before activation is enabled.

## 4. Envelope

Every message has exactly these top-level fields unless a future incompatible protocol version explicitly changes the envelope:

| Field | Type | Rule |
|---|---|---|
| `protocol_version` | integer | MUST equal `2`. |
| `type` | string | One of the message types in Section 5. |
| `message_id` | string | Unique within the sending connection; bounded ASCII identifier. |
| `sequence` | positive integer | Strictly increasing per sender on the connection. `host_hello` and `bootstrap_hello` use sequence 1; the session-binding `status_request` and its `status_response` use sequence 2; subsequent messages continue at 3. |
| `session_id` | string | Host-generated random 256-bit lowercase hex value, bound to the current authenticated connection. Empty in `host_hello` and `bootstrap_hello`; populated from the first post-handshake `status_request` onward. |
| `runtime_identity` | object | Exact Plugin ID, immutable Plugin version, runtime instance ID, and artifact SHA-256 from PBC-0001. |
| `attachment_generation` | positive integer | Exact host-owned attachment generation. |
| `operation_id` | string or null | Required for state-changing operations and their acknowledgements; otherwise null. |
| `body` | object | Message-specific strict object; unknown fields rejected. |

The envelope and each body variant MUST be decoded with strict field validation. Fields MUST NOT be silently ignored or defaulted when required.

### 4.1 Runtime identity

The identity object MUST contain exactly:
- `plugin_id`;
- `plugin_version`;
- `instance_id`;
- `artifact_sha256`.

The values MUST match the immutable bootstrap configuration and the Host's current attachment record exactly. The payload digest and Bootstrap digest are separate configuration bindings and MUST NOT be substituted for the installed artifact digest in RuntimeIdentity.

### 4.2 Connection binding and replay resistance

The Host generates a fresh 32-byte cryptographically secure challenge for every accepted connection. After verifying the Bootstrap response, the Host generates a separate fresh 32-byte session identifier. Both values are lowercase 64-character hex strings.

The Host sends `host_hello` with an empty `session_id`, the expected RuntimeIdentity, attachment generation, and challenge. Bootstrap responds with `bootstrap_hello`, also with an empty `session_id`, echoes the challenge, and reports its validated immutable configuration binding and initial state. Host compares the challenge in constant time and verifies all identity/configuration fields against host-owned evidence.

To complete connection binding without allowing Bootstrap to choose or pre-know the Host-generated session identifier, the Host then sends the first `status_request` with sequence 2 and the fresh session identifier. Bootstrap MUST accept this as the session-binding request only when no session is bound on that connection, bind the supplied identifier to that exact connection, and reply with `status_response` using the same session identifier and Bootstrap sequence 2. The Host considers the session established only after validating this response. No other message type may be used to establish the session.

A session identifier is not a bearer credential and MUST NOT be accepted on another connection. All subsequent messages MUST carry the bound session identifier. The initial `host_hello` and `bootstrap_hello` messages both use sequence 1 and an empty session identifier; after binding, each sender continues at sequence 3 for its next message.

Sequence numbers MUST increase exactly by one for each message from each sender on a session. Duplicate, skipped, reordered, stale-session, or cross-connection messages terminate the connection and leave any in-flight state-changing operation in an ambiguous outcome until reconciled. Reconnect always performs a new handshake with a new challenge and session identifier. No message or operation authorization is replayed across connections.

OS peer authentication is mandatory before the handshake is accepted. Challenge echo and session binding provide freshness and connection binding; neither authenticates a process by itself.

## 5. Message types

Only the following message types are defined in v2. Direction is normative.

| Message | Direction | Purpose |
|---|---|---|
| `host_hello` | Host → Bootstrap | Fresh handshake challenge and expected immutable identity. |
| `bootstrap_hello` | Bootstrap → Host | Challenge echo, configuration binding confirmation, and initial Bootstrap state. |
| `status_request` | Host → Bootstrap | Request current Bootstrap/payload observation. |
| `status_response` | Bootstrap → Host | Return bounded state and payload observation. |
| `activate` | Host → Bootstrap | Explicitly request payload activation after current Core authorization. |
| `deactivate` | Host → Bootstrap | Request payload subtree termination and confirmed absence. |
| `operation_ack` | Bootstrap → Host | Acknowledge acceptance or confirmed completion of a state-changing operation. |
| `heartbeat` | Bootstrap → Host | Periodic liveness and current state observation. |
| `shutdown` | Host → Bootstrap | Request Bootstrap shutdown after payload termination. |
| `shutdown_ack` | Bootstrap → Host | Acknowledge shutdown request; not proof of process exit. |
| `error` | Either direction | Bounded protocol/operation error code. |

There is no arbitrary command, shell, executable path, argument list, environment, policy document, credential, token, or Plugin-controlled payload in any v2 message.

### 5.1 host_hello

Body fields:
- `challenge`: 64 lowercase hex characters representing 32 random bytes.

Host MUST send this only after OS peer authentication has identified the expected Bootstrap process and generation. The challenge is single-use and is never persisted.

### 5.2 bootstrap_hello

Body fields:
- `challenge_echo`: exact challenge from the current `host_hello`;
- `configuration_schema_version`: exact PBC-0001 schema version;
- `configuration_digest`: lowercase SHA-256 digest of the exact immutable configuration bytes consumed by Bootstrap;
- `bootstrap_version`: trusted Bootstrap release version;
- `bootstrap_sha256`: lowercase SHA-256 digest of the running Bootstrap executable;
- `state`: MUST be `dormant` for a new attachment handshake;
- `payload_present`: boolean and MUST be false for a new attachment handshake.

Host MUST verify the configuration digest, Bootstrap version/digest, RuntimeIdentity, generation, challenge, and process identity against host-owned evidence. Any mismatch fails the handshake. Bootstrap MUST NOT claim `dormant` while a payload or payload descendant may still exist.

### 5.3 status_request / status_response

`status_request` has an empty body. The first `status_request` after `bootstrap_hello` is the mandatory session-binding request: Host sends it with sequence 2 and its newly generated session identifier. Bootstrap MUST bind that identifier to the current connection before processing the request, then return `status_response` with the same identifier and sequence 2. The Host MUST NOT send activation or any other state-changing request until this response is validated. Later status requests use the normal per-sender sequence.

`status_response` body fields:
- `state`: one of `dormant`, `activating`, `active`, `deactivating`, `stopping`, `stopped`, `unknown`;
- `payload_observation`: one of `absent`, `present`, `unknown`;
- `payload_generation`: positive integer when a payload process generation is known, otherwise null;
- `last_operation_id`: bounded operation identifier or null.

Status is observation, not authorization. Host MUST treat `unknown` or contradictory state/evidence as not ready and MUST NOT infer process absence from a status message alone. Process-generation identity and OS containment evidence remain authoritative.

### 5.4 activate

Body fields:
- `expected_configuration_digest`: exact configuration digest confirmed during handshake;
- `expected_payload_sha256`: exact payload executable digest from PBC-0001.

The envelope `operation_id` MUST identify a fresh host lifecycle operation. RuntimeIdentity and attachment generation MUST match the immutable configuration.

Host may send `activate` only after:
1. OS peer authentication and fresh v2 handshake succeed;
2. Bootstrap is verified Dormant and no payload exists;
3. the platform/profile containment capability probe succeeds;
4. Core has authorized this exact activation request;
5. the host lifecycle operation and attachment intent are durably bound to this operation ID.

The message carries no authorization token, grant, permission list, or reusable evidence. It is an explicit command from the trusted Host over the authenticated control channel. Bootstrap verifies the immutable configuration binding and protocol state; it does not re-authorize the request.

Bootstrap MUST establish the inner payload containment boundary and all required execution policy before payload code executes. If any setup or verification step fails, payload MUST NOT execute and Bootstrap returns a typed failure or an `unknown` outcome if absence cannot be proven.

### 5.5 deactivate

Body fields:
- `reason`: one of `host_request`, `host_disconnect`, `lease_expired`, `shutdown`.

The envelope `operation_id` MUST identify the current deactivation operation. Bootstrap MUST terminate the complete payload boundary, wait for kernel-backed confirmation that it is empty/terminated, and only then acknowledge successful deactivation and report `dormant`.

A graceful payload request may be attempted within a bounded policy deadline, but it is not evidence of termination. Forced inner-boundary termination is mandatory after the deadline. If termination cannot be confirmed, Bootstrap reports `unknown`; it MUST NOT claim `dormant`.

### 5.6 operation_ack

Body fields:
- `operation`: `activate` or `deactivate`;
- `result`: `accepted`, `succeeded`, `failed`, or `unknown`;
- `state`: current bounded Bootstrap state;
- `payload_observation`: `absent`, `present`, or `unknown`;
- `error_code`: bounded error code or null.

`accepted` means only that Bootstrap has validated and begun the operation. It MUST NOT be interpreted as successful activation/deactivation. Only `succeeded` indicates the operation's specified completion condition; Host still verifies process identity and containment evidence independently.

An acknowledgement MUST echo the operation ID in the envelope and correlate to the exact request. An acknowledgement for an unknown, stale, or different operation is a protocol violation.

### 5.7 heartbeat

Body fields:
- `state`: bounded Bootstrap state;
- `payload_observation`: `absent`, `present`, or `unknown`;
- `last_operation_id`: bounded operation identifier or null.

Heartbeat is Bootstrap-to-Host only. It is liveness telemetry, not proof of payload health, authorization, process containment, or successful termination. Host MUST apply configured deadlines and MUST treat missed heartbeats as a disconnect condition. On disconnect, Bootstrap's independent policy requires payload termination and confirmation before Dormant; Host cannot rely on a final heartbeat.

### 5.8 shutdown / shutdown_ack

`shutdown` has an empty body and is valid only when the payload boundary is confirmed absent. Bootstrap MUST reject or return `unknown` if payload termination is not confirmed.

`shutdown_ack` body contains `result`: `accepted` or `rejected`. It is not proof that the Bootstrap process has exited. Host MUST independently observe and reap the exact Bootstrap process under the outer containment boundary.

### 5.9 error

Body fields:
- `code`: bounded uppercase error code;
- `fatal`: boolean.

Error messages MUST NOT include raw OS error strings, file paths, executable arguments, environment values, secrets, payload output, stack traces, or arbitrary peer-controlled text. A fatal protocol error closes the connection. State-changing operation outcomes remain Unknown unless independently proven.

## 6. Bootstrap state machine

Bootstrap state is distinct from Plugin Module desired state and runtime observation. The protocol exposes the following states:

- `starting`: trusted Bootstrap process initialized but handshake not complete;
- `dormant`: authenticated host session established, no payload process or descendant exists;
- `activating`: activation accepted; inner boundary/payload setup or startup is in progress;
- `active`: payload exists inside verified inner containment boundary;
- `deactivating`: payload termination is in progress;
- `stopping`: Bootstrap is shutting down after payload absence is confirmed;
- `stopped`: Bootstrap is exiting;
- `unknown`: process or containment outcome cannot be proven.

Allowed transitions:

| Current state | Event | Next state | Required condition |
|---|---|---|---|
| starting | valid authenticated handshake | dormant | Immutable config and identity verified; payload absent |
| starting | invalid handshake/config | stopped or unknown | No payload creation; preserve ambiguity if process cleanup uncertain |
| dormant | valid activate | activating | Host command matches identity, generation, operation, and config digest |
| activating | payload + inner boundary verified | active | Payload started only after containment/policy setup |
| activating | proven setup/start failure with no payload | dormant | No payload or descendant exists |
| activating | uncertain process/containment outcome | unknown | Never claim dormant |
| active | valid deactivate / host disconnect | deactivating | Exact current operation/reason |
| deactivating | inner boundary confirmed empty | dormant | Every payload descendant terminated |
| deactivating | termination uncertain | unknown | Preserve attachment evidence |
| dormant | valid shutdown | stopping | Payload absence confirmed |
| stopping | shutdown acknowledged | stopped | Bootstrap begins exit; Host still verifies process exit |
| any non-stopped state | unrecoverable protocol/identity/containment ambiguity | unknown | Fail closed |

There is no transition from `unknown` to `active` or `dormant` based only on a message. Recovery requires host-side process-generation and containment reconciliation; where proof is unavailable, the runtime remains unavailable.

A reconnect creates a new authenticated session. It MUST NOT reactivate a payload. If the previous connection was lost while active, Bootstrap first terminates and confirms the payload boundary, then reports Dormant only after a fresh handshake. If it cannot confirm termination, it reports Unknown and does not accept activation.

## 7. Idempotency and operation ordering

- Every state-changing request has a unique operation ID generated by Host and durably associated with the lifecycle operation before sending.
- Repeating the same request with the same operation ID on the same authenticated session MUST return the existing operation outcome without repeating side effects.
- Reusing an operation ID with different message content, RuntimeIdentity, attachment generation, or operation type is a fatal conflict.
- Operation IDs MUST NOT be reused across attachment generations.
- A new connection does not make an old activation command replayable. Host must reconcile the prior operation and obtain current Core authorization before issuing a new activation operation.
- At most one state-changing operation may be in flight per Bootstrap attachment.
- Host MUST serialize activate, deactivate, and shutdown. A deactivate or shutdown request takes precedence over a not-yet-started activation; the implementation must define an atomic point after which activation is considered started and deactivation is queued/processed.
- Bootstrap MUST reject stale generation, stale session, unexpected sequence, and conflicting operation requests.
- Message acknowledgements and heartbeats are not durable records. Host attachment persistence remains authoritative.

## 8. Disconnect and failure semantics

On control-channel loss while payload is active or activating:
1. Bootstrap MUST stop accepting new control work.
2. Bootstrap MUST terminate the complete inner payload boundary using its independently owned containment handle/capability.
3. Bootstrap MUST confirm the inner boundary is empty/terminated.
4. Only then may it consider itself Dormant and begin bounded reconnect.
5. If termination cannot be confirmed, Bootstrap enters Unknown and MUST NOT reactivate or claim Dormant.
6. If reconnect grace expires, Bootstrap exits; the Host outer boundary remains responsible for Bootstrap and descendant cleanup.

Host MUST NOT interpret EOF, heartbeat timeout, shutdown acknowledgement, or Bootstrap process exit alone as proof that every payload descendant has terminated. The outer containment boundary is the final host-owned cleanup mechanism.

All transport errors, invalid messages, timeouts, sequence gaps, challenge mismatches, identity mismatches, and persistence ambiguities fail closed. No fallback to runtime IPC v1 messages, direct Plugin entrypoint launch, process-group-only cleanup, or weaker platform containment is permitted.

## 9. Required conformance tests

The v2 implementation MUST provide deterministic tests for at least:

| ID | Test | Required result |
|---|---|---|
| BCP-01 | Valid challenge/identity handshake | Session established only after OS peer verification and exact binding checks |
| BCP-02 | Wrong challenge, stale challenge, or replay | Handshake rejected; no session established |
| BCP-03 | Wrong RuntimeIdentity or attachment generation | Fatal mismatch; no payload creation |
| BCP-04 | Wrong Bootstrap digest/configuration digest | Handshake rejected |
| BCP-05 | Unknown fields, duplicate keys, trailing JSON, invalid UTF-8 | Frame rejected before dispatch |
| BCP-06 | Zero/oversized frame and truncated frame | Rejected with bounded allocation and deadline |
| BCP-07 | Duplicate, skipped, reordered, or cross-session sequence | Connection rejected; in-flight operation Unknown |
| BCP-08 | Valid activation after current Core authorization | Bootstrap enters Activating; payload starts only after inner containment proof |
| BCP-09 | Activation without authorization / unsupported platform profile | Host does not send activation; Bootstrap does not create payload |
| BCP-10 | Duplicate identical operation ID/content | Existing operation outcome returned; no duplicate side effect |
| BCP-11 | Same operation ID with different content | Conflict rejected; no second side effect |
| BCP-12 | Deactivate with payload descendants | Inner boundary emptied and confirmed before Dormant acknowledgement |
| BCP-13 | Deactivation timeout or uncertain termination | State Unknown; no Dormant/Stopped claim |
| BCP-14 | Host disconnect while active | Bootstrap terminates payload before reconnect/Dormant |
| BCP-15 | Bootstrap crash while payload active | Host outer boundary removes Bootstrap and payload descendants |
| BCP-16 | Heartbeat timeout | Host treats session as disconnected; no readiness inference |
| BCP-17 | Shutdown acknowledgement before actual process exit | Host still waits for exact Bootstrap process exit/reaping |
| BCP-18 | Reconnect with a fresh challenge | New session; no prior authorization or activation replay |
| BCP-19 | Concurrent activate/deactivate/shutdown | Serialized deterministic state transitions; no conflicting side effects |
| BCP-20 | Error response contains arbitrary diagnostic data | Schema/validator rejects unbounded or sensitive detail |

Tests MUST include property/fuzz coverage for envelope/body decoding, sequence validation, and operation idempotency. OS-specific process containment tests remain separate and mandatory under PBC-0002.

## 10. Compatibility and versioning

- Runtime IPC protocol v1 and its Go types, framing, message names, and behavior remain unchanged.
- Bootstrap Control Protocol v2 is a separate package/schema namespace and must not be routed through v1 message validation.
- PBC-0001's `protocol_version: 2` refers to this Bootstrap Control Protocol v2.
- Unknown protocol versions fail closed. There is no downgrade negotiation.
- Any incompatible envelope, state transition, or message-body change requires a new protocol version and explicit host/bootstrap compatibility policy.
- The initial implementation MUST support one exact protocol version per attachment; no permissive mixed-version parsing.

## 11. Release gate

This contract does not authorize production activation. Before any payload can run, the implementation must additionally demonstrate:
1. strict v2 message schemas, framing, and conformance tests;
2. OS peer authentication and generation-safe Bootstrap identity;
3. immutable PBC-0001 configuration delivery and digest binding;
4. platform-specific outer and inner containment satisfying PBC-0002;
5. current Core authorization before every activation;
6. crash/disconnect/reconnect and operation recovery;
7. resource, filesystem, network, and IPC authority enforcement;
8. host attachment persistence and adversarial end-to-end tests.

Until every gate passes for an explicitly declared platform profile, production Plugin payload activation remains disabled.
