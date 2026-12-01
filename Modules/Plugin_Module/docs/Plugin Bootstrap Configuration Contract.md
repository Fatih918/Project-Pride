# Plugin Bootstrap Configuration Contract

**Contract:** PBC-0001  
**Version:** 1.0.0  
**Status:** Defined — implementation and platform delivery verification pending  
**Related:** PLR-ADR-0008, PLR-ADR-0007, Host Runtime Attachment Persistence Contract

## 1. Purpose

This contract defines the immutable, host-owned configuration record that binds one trusted PRIDE Bootstrap launch to one exact Plugin runtime instance and one verified Plugin payload.

The record is consumed only by the host-distributed Bootstrap. It is not a Plugin manifest, authorization grant, capability declaration, or payload configuration. The JSON Schema at `schemas/plugin-bootstrap-configuration.schema.json` defines its structural shape.

Defining this record does not implement the Bootstrap, prove OS-level immutability, establish process containment, or enable Plugin execution.

## 2. Ownership and trust

- The trusted host creates the record after resolving the exact immutable installed Plugin version and verifying the host-distributed Bootstrap.
- The host supplies the record to the exact Bootstrap instance it launches.
- The Bootstrap validates the complete record and independently verifies the payload file identity and digest before it can accept activation.
- The Plugin payload MUST NOT receive the record, its storage locator, its read handle, or any handle that can read the record.
- Plugin manifest fields MUST NOT select the Bootstrap executable, execution policy, control protocol version, attachment generation, or launch operation.
- The record contains no credentials, bearer tokens, Registry tokens, signing keys, authorization decisions/grants, reusable challenges, raw environment values, database handles, or host IPC endpoint.

The Bootstrap is a trusted launch mechanism, not an authorization authority. Core remains the sole authority for activation authorization.

## 3. Structural format and limits

The serialized record MUST:
- be UTF-8 JSON;
- be no larger than 64 KiB;
- contain exactly one JSON object and no trailing JSON values or non-whitespace data;
- reject invalid UTF-8, duplicate object keys, unknown fields, malformed JSON, and values outside the schema;
- use the exact schema version `1.0.0` and bootstrap control protocol version `2`.

Unknown fields are rejected. A future incompatible record shape requires a new schema version; consumers MUST NOT silently reinterpret fields.

The schema is structural validation only. Implementations MUST additionally enforce the semantic checks in this contract and the path, executable, identity, and filesystem requirements in PLR-ADR-0008.

## 4. Required binding

| Field | Meaning and validation |
|---|---|
| `schema_version` | Exact configuration contract version, currently `1.0.0`. |
| `protocol_version` | Bootstrap control protocol version, currently integer `2`; runtime IPC v1 is unchanged. |
| `runtime_identity` | Exact `instance_id`, `plugin_id`, `plugin_version`, and installed artifact SHA-256. These values MUST match the host's lifecycle request and verified installation record byte-for-byte. |
| `bootstrap.version` | Host-distributed Bootstrap release version selected by the host, never Plugin metadata. |
| `bootstrap.sha256` | Lowercase SHA-256 digest of the exact trusted Bootstrap executable selected and verified by the host. |
| `payload.source` | Either `installed_package` or `runtime_copy`; identifies which host-owned root the relative path is resolved beneath. |
| `payload.relative_path` | Relative locator beneath the selected immutable root. Absolute paths, traversal, empty/dot segments, backslashes, symlinks, special files, and paths escaping the selected root MUST be rejected by semantic validation. |
| `payload.sha256` | Lowercase SHA-256 digest of the exact native payload executable. It is distinct from the installed artifact digest in RuntimeIdentity. |
| `execution_policy_id` | Opaque identifier for a fixed host-owned execution policy. It is not a path, command, environment variable, or policy document supplied by the Plugin. Unknown or unavailable policies fail closed. |
| `attachment_generation` | Positive, monotonically increasing generation for the host-owned runtime attachment. Stale generations MUST be rejected. |
| `launch_operation_id` | Bounded identifier binding this record to the exact host lifecycle launch operation. It MUST match the pending attachment intent. |

The schema deliberately does not carry command-line arguments, payload environment variables, host IPC endpoint locators, credentials, or arbitrary resource-limit values. Those are host-owned launch and containment concerns, not Plugin-controlled configuration.

## 5. Payload path and digest verification

The host MUST select the payload from the exact immutable verified Plugin version or a host-created immutable runtime copy. The payload locator is always relative to the selected root; it is never interpreted relative to the current working directory.

Before activation, the Bootstrap MUST:
1. validate the source kind and relative-path grammar;
2. resolve the path using a platform-appropriate confined filesystem boundary;
3. reject traversal, symlinks, special files, and mutable or replaceable path components;
4. verify the file is a supported native executable for the current host profile;
5. hash the opened executable bytes and compare the result with `payload.sha256`;
6. bind the opened file identity to the executable object it will launch, avoiding a verify-then-reopen substitution window.

Any failure is fail-closed and MUST NOT create a payload process. The Bootstrap MUST NOT fall back to `Manifest.EntryPoint` or another path.

The host-distributed Bootstrap itself MUST be independently verified by the host against the trusted host installation/update metadata before launch. The `bootstrap` object binds the expected version and digest into the launch record; it does not replace host-side Bootstrap verification.

## 6. Immutability and delivery boundary

The host MUST create the record in host-owned private storage and make it immutable for the lifetime of the Bootstrap launch. The exact storage ACL/ownership and transfer mechanism are platform-specific implementation work and MUST be separately specified and adversarially tested before activation can be enabled.

The delivery mechanism MUST satisfy all of the following:
- only the intended Bootstrap process can read the record;
- the payload cannot read the record or obtain its storage locator or handle;
- the Bootstrap cannot modify the record after host creation;
- no ambient path lookup or inherited environment variable is used to discover the record;
- the record is not placed in the Plugin payload working directory;
- the record is not exposed through a general inheritable handle set;
- the host can prove which record bytes were supplied to the Bootstrap.

A same-user file mode bit or an unprotected path alone is not an adequate immutability or isolation boundary. If a platform profile cannot prove the required access boundary, Bootstrap activation on that profile remains unsupported.

The Bootstrap MUST consume and close the configuration read capability before creating the payload process. It MUST NOT pass that capability, a duplicate, or an equivalent path/handle to the payload.

## 7. Lifecycle and authorization rules

- A valid configuration permits only Bootstrap initialization and validation. It does not authorize payload creation.
- The Bootstrap MUST complete OS peer authentication and the fresh identity-bound host handshake, then report `Dormant` before any payload process exists.
- Core MUST authorize the exact runtime activation request after the host has verified the Bootstrap is Dormant.
- Only then may the host send a protocol-v2 activation request bound to the exact RuntimeIdentity and launch operation ID.
- The Bootstrap MUST compare both values with this configuration before creating the payload process.
- Reconnect never reuses an earlier authorization decision. It requires a fresh handshake and a new current Core authorization before any later activation.
- Invalid, stale, mismatched, unauthorized, or ambiguous requests MUST NOT create a payload process.

## 8. Failure behavior

Configuration read, parse, schema, semantic, identity, generation, policy, path, executable, digest, or delivery-boundary failures MUST fail closed.

The host MUST retain an `UNKNOWN` attachment outcome when it cannot prove whether a Bootstrap or payload process exists or has exited. It MUST NOT infer `Dormant`, `Stopped`, or `Released` from a missing PID, missing in-memory record, or configuration cleanup alone.

Configuration cleanup is permitted only after the host has confirmed the relevant process lifecycle outcome and no Bootstrap/payload process can still access the record.

## 9. Explicitly out of scope

This contract does not define:
- the OS-specific configuration ACL, ownership, or protected-handle transfer implementation;
- Linux/macOS process-tree containment or Windows nested Job Object behavior;
- the Bootstrap control protocol-v2 message envelope and state machine;
- the Bootstrap executable, dormant reconnect loop, or payload supervisor;
- Core authorization transport;
- durable separate Bootstrap/payload process identity schema changes;
- production runtime enablement.

These remain separate implementation gates under PLR-ADR-0008. Production Plugin execution MUST remain disabled until all required gates pass.
