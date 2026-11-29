# Plugin Runtime Process Identity Adapter Contract

**Status:** Implemented incrementally — Linux adapter only  
**Scope:** Host-owned process-generation capture and verification for durable runtime attachments  
**Related:** PLR-ADR-0007, Plugin Runtime Attachment Persistence Contract

## 1. Purpose

A persisted PID is only a lookup hint. The host must independently establish that a live process is the same process generation that was originally launched, that it still runs under the expected OS identity, and that its executable is the expected verified artifact.

This adapter is observation evidence only. It does not launch, stop, authorize, reconnect, or activate Plugin workers.

## 2. Port contract

The host supplies a ProcessHandle and the expected executable SHA-256 digest to Capture. Capture returns a ProcessLocator only when it can read a stable process generation before and after inspecting the process, and the live executable digest matches the expected digest.

Verify returns:
- PRESENT only when process generation, effective OS identity, and executable file identity/digest all match.
- ABSENT when the PID does not exist or identifies a different process generation.
- UNKNOWN when access is denied, evidence is incomplete, the process changes during inspection, or any identity comparison is ambiguous.

UNKNOWN is never converted to ABSENT or STOPPED. Callers must retain the attachment record and block readiness when exact identity cannot be established.

## 3. Linux identity evidence

The Linux implementation uses procfs and records:

- **Process generation:** kernel boot ID plus /proc/<pid>/stat start-time ticks (field 22). The parser locates the final closing parenthesis of the comm field before interpreting the remaining fields.
- **OS identity:** effective UID from the second value in /proc/<pid>/status's Uid record.
- **Executable identity:** device number, inode number, and SHA-256 digest of the live /proc/<pid>/exe target.

Capture and Verify read process generation before and after collecting the other evidence. A change during inspection fails closed. Executable inspection is bounded to 128 MiB and verifies the opened file's device/inode against the procfs stat result.

A PID whose current process generation differs from the persisted generation is treated as ABSENT for the old generation; the new process is never adopted.

## 4. Platform availability

The Linux adapter is implemented. Non-Linux builds currently expose an explicit fail-closed adapter that returns UNKNOWN/error and cannot claim reattachment support.

macOS and Windows adapters remain separate follow-up work. They must use kernel-derived process creation/generation identity, effective OS identity, and stable executable file identity; PID, process name, and executable path alone are insufficient.

## 5. Security boundaries

- PID is not an identity or authorization credential.
- No process is reattached based on a matching PID alone.
- Executable digest must match the verified immutable artifact at capture time.
- Inability to read procfs or inspect executable identity is UNKNOWN.
- This implementation does not persist challenges, credentials, authorization grants, or reusable tokens.
- This implementation does not enable production Plugin execution or host startup reattachment.

## 6. Validation

Linux tests cover capture and verification of the current process, executable digest mismatch rejection, and PID-generation mismatch handling. CI must also compile the package on Windows and macOS to ensure unsupported-platform builds fail closed without introducing platform-specific compile failures.
