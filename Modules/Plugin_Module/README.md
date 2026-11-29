# PRIDE Plugin Module

**Status:** Increment 31 — authenticated Linux/macOS/Windows worker IPC transports, confined executable preparation, process-tree supervision, authenticated startup handshake, and bounded graceful shutdown are implemented. OS sandbox/resource enforcement and production host composition remain pending.

## Increment 31 — Authenticated graceful worker shutdown

- Added a host-side graceful shutdown operation over the retained authenticated IPC connection.
- The host sends a versioned `shutdown` message bound to the stop operation ID and exact immutable runtime identity.
- The worker response must be a valid `shutdown_ack` with the same protocol version, request ID, Plugin ID, immutable version, runtime instance ID, and verified artifact digest.
- An acknowledgement is not treated as proof of termination: the supervisor waits for the owned OS process to exit before reporting success.
- Shutdown waits are bounded to five seconds. A confirmed timeout returns the typed stop-timeout failure so the lifecycle RuntimeService can invoke its existing bounded forced-termination fallback.
- Repeated requests with the same operation ID continue waiting without sending a second shutdown message; a conflicting operation after acknowledgement is classified as outcome-unknown.
- Forced termination closes the retained IPC connection before terminating the owned process boundary. Confirmed process exit also releases the connection.
- Tests cover valid acknowledgement plus process exit, timeout followed by forced termination, mismatched acknowledgement, and idempotent replay after exit.
- This increment implements the process-supervisor operation only. It does not add production RuntimePort composition, a worker-side SDK shutdown loop, startup reattachment, or OS sandbox/resource quotas.


The Plugin Module owns SDK-neutral installed Plugin records, local persistence, storage layout, and read-only discovery. The SDK integration adapter is isolated in the nested `sdkadapter` Go module.

The production host boundary and required startup ordering are specified in [Plugin Module Production Host Integration Contract](docs/Plugin%20Module%20Production%20Host%20Integration%20Contract.md). The contract is not evidence that production composition is implemented.

The accepted lifecycle architecture and domain transition model are specified in [Plugin Lifecycle and Runtime Architecture Decision Record](docs/Plugin%20Lifecycle%20and%20Runtime%20Architecture%20Decision%20Record.md) and [Plugin Lifecycle Domain Contract](docs/Plugin%20Lifecycle%20Domain%20Contract.md). Integration boundaries for Core authorization, lifecycle persistence, and the future isolated runtime are specified in [Plugin Lifecycle Boundary Contracts](docs/Plugin%20Lifecycle%20Boundary%20Contracts.md). Lifecycle Enable/Disable and explicit Start/Stop application orchestration, persistence, operation idempotency, per-Plugin fencing, and the SDK-neutral RuntimePort contract are implemented. Runtime intent and runtime-instance identity persistence use SQLite schema v7. Start commits STARTED/RUNNING only after authenticated RuntimePort readiness; Stop commits STOPPED only after graceful shutdown or bounded forced termination confirms it. Ambiguous external outcomes become RECOVERY_REQUIRED. Tests use a fake RuntimePort. Startup runtime reconciliation is implemented. The bounded transport-neutral IPC message/framing/handshake contract is implemented. Linux now has a private Unix-domain socket transport that authenticates both endpoints using kernel peer credentials and exact process IDs. Windows now has a local named-pipe transport with a current-user-only DACL, remote-client rejection, and exact kernel-reported server/client PID checks. macOS now uses kernel-reported LOCAL_PEERPID and LOCAL_PEERCRED credentials for exact process and user checks; production worker execution, sandbox/resource enforcement, and host composition remain pending.

## Increment 30 — Authenticated worker startup handshake\n\n- Added `runtimeprocess.ListenWorkerIPC` adapters over the authenticated Unix-domain socket transports (Linux/macOS) and Windows named-pipe transport. The caller creates the host listener before launching the worker and supplies its opaque endpoint through the fixed bootstrap environment.\n- Added `Supervisor.Authenticate`, which accepts only the exact launched PID through the platform transport, applies the 15-second bounded handshake deadline, sends a fresh 256-bit challenge bound to the complete immutable runtime identity, and validates the worker's `ready` response with constant-time challenge comparison.\n- A process is marked ready only after OS peer authentication and exact protocol, request ID, Plugin ID, version, instance ID, artifact digest, and challenge validation all succeed. Process creation alone remains non-ready.\n- Malformed, mismatched, timed-out, or unauthenticated handshakes close the connection and force-terminate/reap the exact owned process boundary; inability to confirm cleanup returns outcome-unknown.\n- The authenticated connection is retained on the in-memory process record for the next graceful-shutdown increment. No capability invocation messages are added.\n- Added cross-platform unit tests for successful handshake, idempotent replay, wrong operation, identity spoofing, and termination after rejection.\n- This increment does not yet implement graceful shutdown/ack handling, RuntimePort composition, startup reattachment, or OS resource quotas.\n\n## Increment 29 — Windows Job Object process-tree ownership\n\n- Windows workers are created with their primary thread suspended, assigned to a host-owned Job Object, and resumed only after assignment succeeds. This prevents worker code from spawning an uncontained child before process-tree ownership is established.\n- The Job Object enables `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`; forced termination targets the Job Object rather than a caller-supplied PID. The job handle is closed after the direct worker process has been reaped.\n- Assignment or thread-authentication failures fail closed and terminate the suspended worker. Unsupported platforms continue to fail closed.\n- Added a Windows integration test that builds a small native worker which spawns a child, then verifies Job Object termination ends the process tree. CI now runs `runtimeprocess` tests and vet on both Windows and macOS.\n- This is process-tree ownership, not a security sandbox: CPU/memory quotas, filesystem/network restrictions, IPC handshake orchestration, graceful shutdown, and production host composition remain separate work.\n\n## Increment 28 — Initial OS worker process supervisor

- Added a host-owned process supervisor for Linux and macOS. Workers launch directly as native executables without a shell, caller-controlled arguments, inherited stdin, or inherited parent environment.
- The only bootstrap environment values are the host-supplied IPC endpoint locator and protocol version.
- Launch requests bind the operation ID and complete immutable RuntimeIdentity, require an absolute executable and private working directory, and re-hash the prepared executable against its separate executable digest before launch. The executable digest is distinct from the verified package artifact digest.
- Linux/macOS workers start in a dedicated process group. Forced termination targets the owned process group and waits for the direct worker process to be reaped.
- stdout and stderr are continuously drained into separate 64 KiB ring buffers with truncation counts. The supervisor caps tracked processes at 256 and supports idempotent launch replay and operation-ID conflict detection.
- Platforms without a reviewed process-tree ownership implementation fail closed. Linux/macOS use dedicated process groups; Windows uses a Job Object assigned before the worker's primary thread resumes.
- This increment does not perform the authenticated IPC handshake, does not claim Running/Ready, and does not implement graceful IPC shutdown. Those remain separate integration work. OS sandbox/resource enforcement and production RuntimePort composition are also pending.

## Increment 27 — Confined worker executable preparation

- Added a private per-runtime-instance workspace under the Plugin_Storage runtime namespace.
- Added bounded preparation of Manifest.EntryPoint from an immutable installed package using the confined storage root. Entry-point traversal, absolute paths, alternate separators, symlinks, non-regular files, and invalid platform executable formats/architectures fail closed.
- Native executable bytes are copied exclusively into the private per-instance workspace, synced, assigned private executable permissions on Unix, and returned with a SHA-256 digest and size. Existing prepared paths are never overwritten.
- The preparation primitive does not launch a process or establish RuntimePort readiness. Process creation, process-tree supervision, IPC handshake orchestration, OS sandbox/resource controls, and production host composition remain pending.

## Increment 26 — Accepted worker launcher and supervision architecture

- Accepted PLR-ADR-0006, adopting W15–W27 for verified package-relative executable resolution, native executable policy, fixed bootstrap arguments, minimal environment, private per-instance working directory, bounded stdout/stderr draining, process-tree ownership, in-memory supervision, idempotency, bounded handshake, graceful shutdown, forced termination, and unexpected exit handling.
- The host owns every OS process detail; Manifest metadata cannot become arbitrary command/arguments or ambient authority.
- This decision does not implement process launch. OS sandbox/resource controls and production host composition remain mandatory separate gates.
- See [Plugin Worker Launcher and Supervision Architecture Decision Record](docs/Plugin%20Worker%20Launcher%20and%20Supervision%20Architecture%20Decision%20Record.md).

## Increment 25 — Worker launcher and supervision decision review

- Added W15–W27 recommendations for resolving the exact verified Manifest.EntryPoint, validating executable paths, native executable policy, fixed bootstrap arguments, minimal environment, private working directory, bounded stdout/stderr draining, process-tree ownership, in-memory supervision, idempotency, handshake deadlines, graceful shutdown, forced termination, and unexpected-exit handling.
- The review explicitly preserves host ownership of commands, environment, process handles, IPC, and termination. Plugin metadata cannot provide arbitrary host commands or arguments.
- No process launcher or production execution is implemented by this documentation increment. OS sandbox/resource quotas and production host composition remain separate gates.
- See [Plugin Worker Launcher and Supervision Decision Review](docs/Plugin%20Worker%20Launcher%20and%20Supervision%20Decision%20Review.md).

## Increment 24 — macOS authenticated Unix-domain IPC transport

- Added a macOS-only Unix-domain socket listener/dialer using Darwin's kernel peer-credential interfaces: LOCAL_PEERPID for the exact peer process ID and LOCAL_PEERCRED for the peer UID/group credentials.
- Both endpoints require the exact expected PID and current UID. The protocol challenge remains freshness-only and is not used as peer authentication.
- Requires an absolute bounded socket path, a private non-symlink parent directory owned by the current user, no pre-existing socket path, and socket mode 0600.
- Accept supports context cancellation. Listener cleanup removes only the exact socket inode it created.
- Added macOS tests for bidirectional peer identity, unexpected PID rejection, insecure directory rejection, and pre-existing path rejection. CI runs these on macOS.
- This increment does not launch or supervise worker processes and does not provide sandbox/resource enforcement or production host composition.

## Increment 23 — Windows authenticated named-pipe IPC transport

- Added a Windows-only, single-instance named-pipe listener/dialer for host-created local worker IPC.
- The pipe DACL grants access only to the current Windows user and the pipe rejects remote clients.
- Both endpoints verify the exact peer process ID using kernel-reported named-pipe client/server process identity; the protocol challenge remains freshness-only.
- Accept is overlapped and context-cancellable. Pipe names are restricted to a fixed PRIDE prefix and bounded unpredictable suffix.
- Added Windows tests for bidirectional process authentication, unexpected PID rejection, cancellation, and invalid pipe names.
- CI now runs startup and runtime IPC tests on Windows and macOS. macOS currently exercises the fail-closed unsupported Windows transport stub; macOS peer authentication remains a separate implementation.
- This increment does not launch or supervise worker processes and does not provide sandbox/resource enforcement or production host composition.

## Increment 22 — Linux authenticated Unix-domain IPC transport

- Added a Linux-only Unix-domain socket listener/dialer for host-created local IPC; non-Linux builds fail closed with `ErrUnsupportedTransport`.
- Requires an absolute bounded socket path, a private non-symlink parent directory owned by the current user, no pre-existing socket path, and a socket mode of `0600`.
- Authenticates both accepted worker peers and connected host peers with kernel `SO_PEERCRED`, requiring the exact expected PID and current UID. A protocol challenge remains freshness-only and is not used as peer authentication.
- Accept supports context cancellation and rejects unexpected peers. Listener cleanup removes only the exact socket inode it created.
- Linux tests cover bidirectional peer identity, unexpected PID rejection, insecure directory rejection, and pre-existing path rejection.
- Windows named pipes, macOS peer authentication, process launch/supervision, resource controls, and production RuntimePort composition remain out of scope.

## Increment 21 — Worker IPC protocol foundation

- Accepted PLR-ADR-0005 for one OS process per active runtime instance, host-owned supervision, host-created local IPC, OS peer authentication plus a per-launch freshness challenge, bounded handshake/framing, deny-by-default worker authority, and mandatory OS resource enforcement.
- Added the transport-neutral `runtimeipc` protocol package with a 64 KiB length-prefixed frame bound, strict UTF-8/JSON decoding, unknown/duplicate-key rejection, bounded nesting, typed lifecycle/control messages, host challenge generation, and exact identity/challenge handshake validation.
- The challenge is a freshness mechanism, not peer authentication. No production transport, process launcher, sandbox, resource controls, capability invocation, or host composition is included in this increment.

## Increment 20 — RuntimePort orchestration

- Added explicit Start and Stop lifecycle actions, separate from administrative Enable and Disable.
- Added a RuntimeService that resolves an exact immutable verified artifact, obtains fresh Core authorization, reserves the existing per-Plugin fenced operation lease, and invokes the SDK-neutral RuntimePort.
- Start uses a host-generated runtime instance ID and persists the exact Plugin/version/SHA-256 identity in the operation journal before invoking the RuntimePort.
- Runtime intent becomes STARTED and observation becomes RUNNING only after the RuntimePort returns the exact requested identity with authenticated readiness.
- Stop targets the persisted immutable runtime identity, tries graceful shutdown first, and falls back to bounded forced termination only after a stop timeout.
- Runtime intent/observation and the terminal operation outcome are committed atomically. Unknown external outcomes or post-side-effect commit failures become RECOVERY_REQUIRED; they are never reported as ordinary failures.
- SQLite schema v7 adds the runtime-instance registry and expands the lifecycle operation journal to START/STOP, preserving existing v6 operations and leases through migration.
- Application and SQLite integration tests use a fake RuntimePort. No production worker, sandbox, IPC, startup runtime reconciliation, automatic restart, or production host wiring is included.

## Versioned capability dependency evaluation

- The versioned Capability Catalog exposes descriptive candidate declarations; Core retains final provider selection.
- `Service.EvaluateCapabilityDependencies` discovers a bounded transitive declaration graph rooted at installed Plugins and evaluates required/optional dependency declarations.
- Each evaluation reads the installed registry once and uses that immutable in-memory snapshot for roots and all transitive candidate queries, preventing mixed-time dependency graphs.
- Evaluation is limited to 64 roots and 256 unique declaration nodes; it preserves all compatible provider candidates and reports potential required-dependency cycles.
- Disabled/unavailable Plugins remain visible. The operation performs no provider selection, lifecycle filtering, authorization, composition, or invocation.
- The application boundary and deterministic result semantics are specified in [Plugin Capability Dependency Evaluation Contract](docs/Plugin%20Capability%20Dependency%20Evaluation%20Contract.md).
- Conformance and discovery tests cover multiple candidates, SemVer matching, missing required/optional dependencies, deterministic results, one-snapshot consistency, required cycles, and optional-only cycles. Run `go test ./conformance/open-capability/v1`.

## Increment 13 — Trust configuration transport

- Added `artifactverify.HTTPTrustConfigurationSource` for a distribution-configured HTTPS endpoint; no Marketplace endpoint or authentication protocol is invented.
- Requires an exact hostname allowlist, HTTPS, port 443, TLS 1.2+, no redirects, no environment proxy, and DNS resolution that rejects non-public destinations.
- Bounds response headers to 64 KiB, trust JSON to 1 MiB, and request timeout to 1–60 seconds; requires HTTP 200 and `application/json`.
- Keeps transport separate from trust: fetched bytes remain untrusted until `TrustResolver` verifies the Ed25519 signature against distribution-provisioned bootstrap public keys.
- Documents the release-controlled bootstrap-key provisioning boundary. No fabricated production key or insecure environment override is included.
- The actual trust endpoint, bootstrap public-key value, Marketplace service authentication, and production composition root remain distribution/service responsibilities.

## Increment 14 — Authenticated Registry descriptor resolution

- Added a strict immutable Registry release-reference parser and typed descriptor-resolution request bound to namespace, Plugin ID, release ID, and expected version.
- Added a host-configured HTTPS descriptor resolver with a host-owned audience-scoped bearer-token provider.
- Enforced TLS 1.2+, exact configured origins, disabled redirects and environment proxies, connection-time public-address validation, bounded response handling, identity content encoding, and exact raw descriptor preservation.
- Added safe typed HTTP errors, bounded Retry-After handling, cancellation propagation, and identity validation before artifact download.
- The actual Registry origin mapping, token issuer/provider, credentials, Marketplace signer, trust service, bootstrap key material, and production host composition remain deployment/service responsibilities.

## Increment 12 — Registry artifact acquisition

- Added an SDK-neutral `DescriptorResolver` port that resolves an opaque immutable source reference into the exact signed Marketplace descriptor.
- Added `installation/acquisition.HTTPArtifactAcquirer` to download the ZIP from the descriptor's HTTPS locator while preserving the exact descriptor bytes for downstream verification.
- Enforced exact artifact-host allowlisting, TLS 1.2+, no redirects/proxies, non-public DNS address rejection, bounded timeouts/headers, context-aware streaming, and PZIP-0001's 100 MiB compressed-size ceiling.
- Required actual downloaded bytes to match the descriptor's declared size; partial artifact files are removed after acquisition failures.
- Kept signature and SHA-256 verification in `installation/artifactverify`; acquisition does not treat downloaded metadata as trusted.
- The production Registry origin mapping and host-owned token provider remain deployment dependencies; the authenticated descriptor resolver and its API contract are implemented.

## Implemented

### Domain and registry foundation
- Domain types for Plugin identity, developer-owned Manifest data, Plugin type/state, capability declarations, and protected permission metadata.
- Domain validation for required Manifest fields, identity consistency, valid type/state values, and duplicate/empty capability or permission identifiers.
- A narrow registry repository interface with create, get, and list operations.
- A deterministic in-memory repository for tests and local development, with duplicate-ID rejection and defensive copies.

### Discovery application service
- Five read-only queries: list, get, find by exact capability ID, get metadata, and get operational state.
- Type and state filters, deterministic Plugin ID ordering, opaque versioned pagination tokens, and context/error propagation.

### Startup recovery gate
- `startup.Initialize` runs the installation recovery coordinator before constructing and returning the read-only discovery service.
- Recovery errors fail closed: the function returns no discovery service, preventing callers using this entry point from exposing Plugins with unreconciled installation state.
- The host retains ownership of repository/storage lifetimes and must close resources if initialization fails.
- `startup.AcquireRecoveryLock` provides an OS advisory lock on the persistent `Plugin_Storage/startup-recovery.lock` file (Linux, macOS, and Windows); it waits with context cancellation and is released on close or process termination. The host must retain the lock for the full Plugin subsystem lifetime so a second process cannot recover another process's active installation operation.
- The lock requires a local filesystem with reliable advisory-lock semantics. Network/shared filesystems must not be used unless their locking behavior is independently validated; unsupported operating systems fail closed. The host must not delete the persistent lock file.
- This is a Module-level startup boundary, not a production executable or Core composition root; the production host must still wire real dependencies, acquire `startup.AcquireRecoveryLock` before initialization, and retain it until Plugin subsystem shutdown.

### SDK discovery integration
- A separate `sdkadapter` Go module implements `pride-plugin-sdk/server.DiscoveryPort`.
- All five SDK discovery operations delegate to the Module discovery application service.
- Explicit mapping between Module domain types and SDK-neutral server DTOs.
- Stable domain-error mapping; cancellation and deadlines are preserved.
- gRPC `bufconn` integration tests cover all five RPCs.

### Local storage and SQLite persistence
- Platform-aware PRIDE user-data root resolution, including `PRIDE_USER_DATA_DIR` override.
- Local `Plugin_Storage` layout for installed artifacts, plugin data, cache, temporary files, and quarantine.
- Validated path helpers with traversal and symlink-containment checks.
- Operation-scoped temporary and quarantine path resolution, plus exclusive private staging-directory creation.
- Root-confined filesystem adapter for operation workspaces and exclusive `artifact.zip` creation/read/removal.
- Canonical `Plugin_Storage`-relative path generation and safe resolution to absolute OS paths; persisted paths never depend on the process working directory.
- SQLite-backed implementation of the existing `registry.Repository` contract using `modernc.org/sqlite`.
- Versioned schema initialization, deterministic listing, context-aware operations, JSON persistence, and repository error mapping.
- SQLite schema v3 persists the accepted trust sequence and raw-configuration SHA-256 digest; a single conditional UPSERT atomically rejects rollback/equivocation and permits exact replay.

### Lifecycle and runtime foundation

- Durable runtime intent is distinct from administrative desired state and observed runtime health: `STOPPED` or `STARTED`.
- Existing and newly created lifecycle records default to `STOPPED`; SQLite schema v6 migrates v5 records with that safe default.
- Enable preserves runtime intent and never starts a Plugin. Disable atomically sets desired state to Disabled and runtime intent to Stopped while preserving the last truthful runtime observation.
- Runtime intent transitions and SQLite migration are covered by domain and persistence tests.
- The SDK-neutral RuntimePort binds each worker instance to an immutable Plugin version, verified artifact digest, and host-generated instance identity. It defines Start, graceful Stop, force Terminate, and Observe contracts.
- RuntimePort is a boundary only: the production process launcher, OS-authenticated IPC transport, sandbox, resource enforcement, and host composition are not yet implemented.

### Installation application service
- Package inspection returns developer-owned Manifest data separately from platform-owned Plugin type, state, capabilities, and permission metadata.
- Bounded ZIP inspector performs classic-ZIP preflight, ZIP64 rejection, path/type/entry validation, duplicate-key-safe Manifest decoding, and PZIP-0001 resource checks.
- Secure ZIP extractor revalidates the staged archive, streams only `package/` payload files, enforces actual per-file and cumulative byte limits, and removes partial output on failure.
- Artifact verifier validates the versioned Registry descriptor, checks Plugin/version/media type/HTTPS locator, verifies Ed25519 signatures over RFC 8785 JCS canonical payloads, and hashes the exact staged ZIP with SHA-256.
- Trust resolver authenticates remote trust configurations against distribution-provisioned Ed25519 bootstrap keys, enforces key validity/revocation, and delegates monotonic sequence/equivocation protection to the SQLite-backed store.
- Bounded HTTPS trust transport retrieves the signed trust document without treating transport success as authenticity.
- Installation orchestration verifies before extraction and verifies again after extraction before recording VERIFIED, reducing the chance that a changed staged archive is promoted.
- Storage adapter resolves immutable installation destinations as canonical Plugin_Storage-relative paths and creates extraction outputs exclusively through its `os.Root` confinement.
- Descriptor schema 1.1.0 requires typed `platform_metadata` inside the Marketplace-signed descriptor; the verifier validates its shape and returns it only after Ed25519 signature and SHA-256 digest verification.
- Installation assembles the Plugin aggregate from verifier-returned metadata; no mutable Plugin ID/version metadata lookup is used.
- Recovery extracts metadata from the exact signed descriptor bytes persisted in the operation journal and never performs a second metadata lookup.
- Descriptor schema 1.0.0 is rejected for new installs and auto-commit recovery; legacy PROMOTED operations are quarantined with `RECOVERY_LEGACY_DESCRIPTOR_UNSUPPORTED`.
- SDK-neutral orchestration of operation-scoped staging creation, artifact acquisition, package inspection, payload extraction, artifact verification, filesystem promotion, and atomic installation persistence through injected ports.
- Confined filesystem promotion adapter atomically renames the complete verified operation workspace from `temporary/<operation-id>` to `installed/<plugin-id>/<version>` on the same Plugin_Storage filesystem; validates canonical paths and staged contents, and rejects an existing destination.
- Durable operation phase recording and recoverable handling when the post-promotion database commit fails.
- SQLite schema v4 persists the exact signed Registry artifact descriptor bytes with each STAGED operation (bounded to 1 MiB), allowing recovery to repeat signature, trust-key, descriptor, and artifact-digest verification after restart.
- Startup recovery coordinator reconciles PREPARING/STAGED/VERIFIED operations by quarantining their incomplete workspaces and marking them rolled back; it never resumes untrusted partial staging.
- PROMOTED recovery reopens the final artifact through the confined storage adapter, re-inspects the ZIP/Manifest, extracts platform metadata from the exact persisted descriptor, repeats descriptor/signature/digest verification, compares persisted verification evidence, validates the Plugin aggregate, and atomically completes the installation commit.
- Missing descriptor evidence and definitive package/cryptographic failures fail closed and quarantine the uncommitted artifact; transient trust or database failures leave PROMOTED operations retryable.
- Confined artifact reads now support both temporary workspaces and installed-version directories; quarantine moves are operation-scoped, root-confined, no-overwrite, and idempotent after a completed move.

## Architectural boundaries

- Domain, registry, discovery, and installation application packages do not depend on generated Protobuf types or the Plugin SDK.
- SDK integration dependency is isolated in `sdkadapter/go.mod`.
- The SDK adapter contains translation logic only; it does not access repositories directly or implement authorization, capability selection, lifecycle, loading, or execution.
- Manifest identity/descriptive fields remain separate from platform/Marketplace-owned capability and permission metadata.
- Permission IDs are metadata only; authorization remains outside this module.
- Core owns capability matching and candidate selection.
- SQLite stores structured metadata; Plugin package files belong in local `Plugin_Storage`.
- The application service keeps Registry parsing and HTTP transport behind the acquisition adapter; it does not own endpoint configuration, credentials, or trust policy.

## RuntimePort supervisor adapter

- `runtimeprocess.RuntimePortAdapter` implements the lifecycle package's SDK-neutral `RuntimePort` by composing worker launch, authenticated startup handshake, graceful shutdown, forced termination, and process observation.
- Host-specific verified executable preparation and IPC listener creation are injected through `WorkerPreparationPort`; configuration and isolation references remain opaque at the Module boundary.
- `Observe` reports `UNKNOWN` when the process is absent from the in-memory supervisor. It never infers `STOPPED` from a missing process record, because that does not prove the operating-system process exited after a host restart.
- The adapter is an integration primitive, not a production host composition or a complete sandbox. Hosts must provide OS-enforced resource/isolation controls and startup reattachment before enabling untrusted Plugin execution.

## Not implemented yet

- Production Marketplace signing and remote trust-configuration service.
- Actual distribution bootstrap public-key value and release/build provisioning.
- Production composition-root wiring for the Registry resolver, trust source, bootstrap keys, artifact verifier, and final-path adapter.
- Production Core/application composition and invocation of `startup.Initialize` before plugin discovery/execution; the Module-level gate exists but no production executable or composition root currently wires it.
- Uninstall and destructive cleanup.
- Production host composition remains incomplete. The new `runtimeprocess.RuntimePortAdapter` composes the supervisor with the SDK-neutral lifecycle port through an injected `WorkerPreparationPort`; a production host must still implement verified executable preparation, private IPC endpoint creation, configuration/isolation resolution, OS sandbox/resource enforcement, and startup reattachment. Capability invocation remains a separate gate.
- Permission authorization.

PTS-0001 defines the accepted local storage and persistence contract. PTS-0004 and DCR-0001 finalize the path, artifact descriptor, ZIP, signature/trust, and Manifest JSON contracts. The application service coordinates injected ports only. Authenticated Registry descriptor resolution, bounded artifact acquisition, signed artifact verification, bounded trust transport, filesystem promotion, and startup recovery components are implemented. Production installation remains disabled until the host supplies the real Registry origin mapping and token provider, the Marketplace operates the signed trust-configuration service, release-controlled bootstrap public keys are provisioned, the Marketplace signer emits descriptor schema 1.1.0 with the accepted signed platform-metadata object, and the production composition root wires these dependencies behind the fail-closed startup gate.

The detailed deployment boundary is in `docs/Trust Configuration Transport and Bootstrap-Key Provisioning.md`.

## Checks

Run Module checks from this directory:

```sh
gofmt -w .
go test ./...
go vet ./...
```

Run SDK adapter integration checks from `sdkadapter/`:

```sh
gofmt -w .
go test ./...
go vet ./...
```

The accepted PZIP-0001 policy fixes the ZIP processing limits: 100 MiB compressed archive, 512 MiB total expanded bytes, 128 MiB per file, 10,000 entries, directory depth 32, per-entry compression ratio 100:1, normalized path length 240 bytes, and 16 MiB parser metadata budget.


## Quarantine retention

- Added an SDK-neutral retention service with defaults of 30 days, 100 quarantine operation directories, and 1 GiB aggregate regular-file size.
- Cleanup is restricted to journal-confirmed `FAILED` and `ROLLED_BACK` operations; missing or non-terminal records are retained.
- The confined storage adapter inventories recursive regular-file sizes and deletes only validated `quarantine/<operation-id>` directories; symlinks and special files fail closed.
- The host must invoke retention only after durable operation storage is available. No background scheduler or production composition wiring is added in this increment.
- See [Plugin Quarantine Retention Policy](docs/Plugin%20Quarantine%20Retention%20Policy.md).
