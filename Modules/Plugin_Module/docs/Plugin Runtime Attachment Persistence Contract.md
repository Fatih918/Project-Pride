# Host Runtime Attachment Persistence Contract

**Status:** Implemented as a host-side persistence primitive; not production runtime enablement.

## Purpose

The Plugin Module's `lifecycle.RuntimeIdentity` remains platform-neutral. The host needs separate durable evidence to locate and reauthenticate an OS process after a host restart. This package stores that evidence without importing Plugin Module domain or lifecycle types.

## Ownership boundary

- `host/runtimeattachment` is owned by the trusted host integration.
- The host supplies its own SQLite database handle. The package does not open files, choose a data directory, or own database lifetime.
- Attachment schema versioning uses the host-owned `host_runtime_attachment_schema` table. It does not change the Plugin Module registry's `PRAGMA user_version`.
- The host must keep the attachment database on a local filesystem with reliable SQLite locking and durability semantics.
- The package is not a process supervisor, sandbox, authorization service, or IPC implementation.

## Durable record

Each record binds:
- runtime instance ID, Plugin ID, immutable Plugin version, and verified artifact SHA-256;
- attachment state, immutable monotonically increasing `AttachmentGeneration`, and mutable `Revision`;
- OS platform and host session ID;
- process PID as a lookup hint, plus process-generation identity, effective OS identity, and executable identity;
- private workspace and IPC endpoint locators;
- launch operation ID and bounded timestamps.

No bearer token, IPC challenge, Registry token, signing key, Plugin credential, raw environment, or authorization grant is persisted.

A process locator is mandatory for `SPAWNED`, `AUTHENTICATED`, and `RELEASING`. `PREPARING` and `UNKNOWN` may exist without a locator because a crash can occur before a process is created or its identity is captured. Partial process locators are rejected.

## State and concurrency

States are `PREPARING`, `SPAWNED`, `AUTHENTICATED`, `RELEASING`, `RELEASED`, and `UNKNOWN`.

Every update uses compare-and-swap with the expected `Revision`. A successful update increments `Revision` exactly once and preserves `AttachmentGeneration`. New attachments receive the next monotonically increasing generation for their Plugin ID and start at revision 1. Identity, platform, host session, workspace, endpoint, launch operation, and creation time are immutable after creation.

The repository enforces:
- one active attachment per Plugin ID;
- one active record per platform/process-generation locator;
- unique runtime instance IDs, including released history;
- a bounded active-record query (maximum 256).

`UNKNOWN` is not treated as stopped. It may only advance after the host has independently established the required process and handshake evidence. A missing or ambiguous record must block readiness.

## Process identity abstraction

`ProcessIdentityPort` separates OS-specific process-generation capture and verification from persistence. PID alone is never sufficient. An implementation must use kernel/OS process identity facilities and verify effective OS identity and executable identity. If the platform cannot reliably do so, it must return `UNKNOWN` or an error and must not support reattachment.

## Migration and failure behavior

The host-owned schema is initialized transactionally. A database with a newer attachment schema version is rejected. SQLite constraint violations, stale attachment generations, stale revisions, and invalid transitions fail closed. Schema v1 migration initializes `AttachmentGeneration` from the former `generation` value and `Revision` to 1 in one transaction; all existing identity, process, locator, operation, and timestamp fields are preserved. Released records are retained as history; cleanup/retention policy is intentionally deferred.

## Not implemented by this increment

- OS-specific process-generation capture or verification adapters.
- Stable endpoint recreation and worker reconnect.
- Fresh IPC challenge-response reattachment.
- Dormant bootstrap launch protocol and authorization before execution.
- Startup/shutdown production composition.
- Automatic restart, capability invocation, or a complete sandbox.

Merging this package does not enable production Plugin execution.
