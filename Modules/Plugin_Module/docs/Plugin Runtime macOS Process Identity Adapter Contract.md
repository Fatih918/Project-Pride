# macOS Runtime Process Identity Adapter

## Scope

The Darwin adapter implements the host-owned `ProcessIdentityPort` for macOS.
It is an identity-observation primitive only. It does not reconnect IPC, launch
or stop workers, authorize Plugin execution, or enable production runtime
reattachment.

## Evidence

The adapter obtains process information from the kernel through
`kern.proc.pid` and derives a process generation from the kernel boot time
and process start time. It binds the effective UID from the process credential
snapshot and resolves the executable path through `kern.proc.pathname`.

Executable identity includes the filesystem device, inode, file generation,
and SHA-256 digest. The file must be a regular file within the shared 128 MiB
inspection bound. The adapter checks the opened file against the path stat
before hashing and re-reads process identity after inspection.

## Semantics

- A missing PID or a different process generation is `ABSENT` for the
  persisted process generation.
- A matching process generation with a changed UID or executable identity is
  `UNKNOWN`.
- Permission failures, unavailable kernel evidence, malformed records,
  unstable observations, and other ambiguous conditions fail closed as
  `UNKNOWN` during verification.
- Capture rejects invalid handles, invalid expected digests, unstable process
  observations, and executable digest mismatches.
- PID is only a lookup hint; it is never treated as process identity.

## Platform boundary

Linux and macOS have kernel-backed process-generation adapters. Windows remains
explicitly fail-closed pending its own process-generation and executable
identity implementation. This adapter does not change the runtime host
composition or production readiness gate.

## Validation

Darwin-specific tests cover capture and verification of the current process
and executable digest mismatch rejection. CI cross-compilation validates the
Darwin build; execution of the Darwin tests requires a macOS runner.
