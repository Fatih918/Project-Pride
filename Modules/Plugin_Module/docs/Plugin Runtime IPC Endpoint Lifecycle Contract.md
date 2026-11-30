# Plugin Runtime IPC Endpoint Lifecycle Contract

**Status:** Implementation contract derived from accepted PLR-ADR-0005 and PLR-ADR-0007.  
**Scope:** Host-owned local IPC endpoint creation, repeated connection acceptance, endpoint recreation, and worker reconnect behavior.  
**Non-goal:** This contract does not implement process adoption, reattachment authorization, capability invocation, or production runtime enablement.

## 1. Ownership and identity

The trusted host owns the endpoint for one exact runtime attachment. The endpoint locator is stable for the lifetime of that attachment and is stored only in the host-owned attachment repository.

The locator is not a credential. Possession of the path or pipe name grants no authority. The endpoint MUST remain local-only and MUST be protected by the host-owned private workspace, filesystem permissions or named-pipe DACL, and OS peer authentication.

The endpoint MUST be bound to the immutable runtime identity:
- Plugin ID;
- immutable Plugin version;
- host-generated runtime instance ID;
- verified artifact SHA-256 digest;
- attachment generation.

The Plugin Module's platform-neutral RuntimeIdentity MUST NOT gain OS endpoint or process fields.

## 2. Listener lifecycle

A listener represents a persistent endpoint, not a single connection.

- It MUST accept more than one connection over its lifetime.
- Each accepted connection is independently authenticated and independently handshaken.
- A failed, malformed, stale, or unauthenticated connection MUST be closed without permanently consuming the endpoint.
- Closing the listener MUST prevent new accepts, unblock an outstanding accept, and release only filesystem/socket objects that still match the listener's originally created object identity.
- Concurrent accept operations MUST be serialized or explicitly rejected; they MUST NOT race endpoint ownership or cleanup.
- The host MUST retain the listener while the runtime attachment is active and close it only as part of ordered attachment cleanup or host shutdown.

The listener MUST NOT treat a previously authenticated connection as a standing session. A reconnect always creates a new connection and a new authentication context.

## 3. Platform transport requirements

### Linux and macOS

- Use a host-created Unix-domain socket beneath a private, host-owned runtime directory.
- The directory MUST be non-symlink, owned by the current host OS identity, and inaccessible to group/other users.
- The socket MUST be non-symlink and private to the host OS identity.
- The listener MUST capture kernel peer credentials for every accepted connection.
- The peer UID MUST match the expected worker OS identity.
- The peer PID is a lookup hint only. The host MUST compare it with the persisted process-generation identity and verify the exact executable identity before accepting the worker as the attached process.
- The listener MUST NOT require the original host PID to remain constant across host restart. Host PID is not the worker identity.

### Windows

- Use a host-created named pipe with a DACL restricted to the intended OS user and remote clients rejected.
- The listener MUST create a fresh named-pipe instance after handing off each accepted connection, preserving the same stable pipe name and security descriptor.
- The kernel-reported client PID MUST be captured for each connection. It is a lookup hint and MUST be checked against the host's verified process-generation record before the handshake can establish attachment.
- The client-side server PID check MUST remain available for initial launch, but a reconnecting worker MUST NOT trust a persisted host PID across host restart.
- PLR-ADR-0007's Job Object KILL_ON_JOB_CLOSE policy remains authoritative: after host termination, Windows workers are expected to exit. Windows startup MUST verify exact prior process absence generation-safely; it MUST NOT reattach a surviving worker by weakening the Job Object policy.

## 4. Peer verification boundary

Transport acceptance and process identity verification are separate steps.

The transport MUST provide kernel-derived peer credentials and enforce same-user/local endpoint restrictions. The host attachment manager MUST then verify:
1. PID resolves to the exact persisted process generation;
2. effective OS identity matches the attachment;
3. executable file identity and digest match the expected bootstrap executable;
4. immutable RuntimeIdentity and attachment generation match the pending attachment.

A peer PID supplied by the worker, a process name, endpoint locator, executable path, or successful socket connection MUST never satisfy these checks by itself.

The endpoint layer MUST NOT silently convert an identity mismatch into a successful connection. It may return a transport-authenticated connection to the host verifier, but the connection MUST remain untrusted and MUST NOT receive Plugin authority until all checks pass.

## 5. Fresh handshake per connection

After OS peer verification, every connection MUST execute the existing bounded, versioned runtime IPC handshake with a newly generated 32-byte cryptographically secure challenge.

The handshake MUST bind protocol version, Plugin ID, immutable version, runtime instance ID, artifact digest, and attachment generation. Challenge values are single-use, compared in constant time, and never persisted.

A successful handshake restores only the host's authenticated control/observation channel. It does not authorize Plugin work. The worker remains dormant until the host obtains current Core authorization and explicitly releases it under the accepted host composition contract.

## 6. Worker reconnect behavior

A worker-side bootstrap may reconnect only to its fixed host-provided endpoint locator.

- Reconnect attempts MUST use bounded exponential backoff with jitter.
- The backoff MUST have a configured maximum delay and an overall host-configured grace period.
- The worker MUST remain dormant and MUST NOT execute Plugin entrypoint code, capability work, or retain usable host capabilities while disconnected.
- The worker MUST exit when the grace period expires.
- Reconnect loops MUST be cancellable and MUST close partially established connections.
- The endpoint locator MUST NOT be accepted from Plugin metadata or an untrusted reconnect message.

The exact backoff base, maximum delay, jitter range, and grace-period defaults are host deployment policy and MUST be explicitly configured before production enablement; this contract does not invent numeric defaults.

## 7. Cleanup and crash behavior

Normal cleanup MUST follow PLR-ADR-0007 ordering:
1. confirm exact worker process exit;
2. close accepted IPC connections and listener;
3. reap/forget process supervision resources;
4. release the private workspace and endpoint;
5. transition the attachment record to Released.

A shutdown acknowledgement is not proof of process exit. If process identity, termination, listener ownership, or cleanup is ambiguous, retain attachment evidence and report Unknown.

On Linux/macOS, host restart may recreate the stable endpoint only after attachment reconciliation and process-generation verification permit a reattachment attempt. On Windows, Job Object crash semantics require generation-safe confirmation that the old worker is gone instead of reattachment.

## 8. Required conformance tests

The implementation MUST test at least:

- two or more sequential successful connections to one listener;
- malformed/unauthenticated connection followed by a valid connection;
- listener close while Accept is blocked;
- concurrent Accept behavior;
- Unix peer UID mismatch and PID mismatch;
- socket path replacement before cleanup (replacement MUST NOT be removed);
- Windows named-pipe instance recreation after connection handoff;
- Windows remote-client rejection and DACL enforcement;
- reconnect with a changed host PID without trusting a stale expected PID;
- worker reconnect timeout and cancellation;
- fresh challenge on every connection and replay rejection;
- process PID reuse, generation mismatch, executable replacement, and attachment-generation mismatch;
- host crash at every attachment cleanup boundary.

## 9. Explicit implementation boundaries

This contract does not claim that reconnect is implemented. The following remain separate required increments:
- reusable cross-platform listener implementation and transport conformance;
- worker bootstrap reconnect loop and enforceable dormant state;
- host process adoption and generation-safe process handle abstraction;
- fresh reattachment handshake and supervisor integration;
- current Core authorization before worker release;
- crash-safe launch/cleanup and production host composition.

Production Plugin execution remains disabled until all PLR-ADR-0007 readiness gates are met.
