# Windows Plugin Nested Job Object Containment Design

**Contract:** PBC-WINDOWS-0001  
**Version:** 0.1.0  
**Status:** Proposed design — implementation and platform approval pending  
**Related:** PLR-ADR-0008, PBC-0001, PBC-0002

## 1. Decision summary

Use a two-level Windows Job Object hierarchy as the candidate containment mechanism:

- **Outer runtime Job Object:** created and owned by the host; contains the trusted Bootstrap and every descendant.
- **Inner payload Job Object:** created and controlled by Bootstrap; contains the Plugin payload and every descendant.

Both jobs require `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`. Breakaway must remain disabled. The payload must never receive either Job Object handle or rights that permit it to alter job membership or limits.

Windows 8 / Windows Server 2012 introduced nested Job Object support, but that fact alone does not establish that a particular hierarchy, limit combination, launch context, or deployment baseline satisfies PBC-0002. Every declared Windows baseline must pass the compatibility probes and adversarial tests in this design.

This is a design proposal only. It does not approve Windows Plugin activation or replace the current single-job supervisor with a production nested implementation.

## 2. Security objectives and threat model

Assume the native Plugin payload is hostile. It may create arbitrary descendants, ignore graceful shutdown, race termination, attempt breakaway, retain inherited handles, and exhaust resources.

Required properties:

1. Bootstrap and all descendants remain inside the host-owned outer job.
2. Plugin payload and all descendants remain inside the Bootstrap-owned inner job, which is nested beneath the outer job.
3. Bootstrap can terminate the inner job without terminating itself.
4. Host can terminate the outer job without Bootstrap cooperation.
5. Closing the host's final outer-job handle kills the complete runtime tree.
6. Closing Bootstrap's final inner-job handle kills the complete payload tree.
7. Payload cannot obtain or duplicate either controlling job handle or escape either job.
8. Both process assignments occur before the corresponding untrusted process executes its first instruction.
9. Termination is confirmed by job/process state, not inferred from the root process exiting.

Kernel compromise and arbitrary host compromise are out of scope. Payload privilege must not be sufficient to escape containment.

## 3. Ownership and handle model

| Resource | Owner | Permitted access |
|---|---|---|
| Outer runtime Job Object | Host | Host retains a non-inheritable handle with required query/terminate rights |
| Inner payload Job Object | Bootstrap | Bootstrap retains a non-inheritable handle with required query/terminate rights |
| Bootstrap process handle | Host | Minimum rights needed for lifecycle observation and process management |
| Payload process/thread handles | Bootstrap during creation | Minimum rights; closed after assignment and resume where possible |
| Outer Job Object handle | Never Bootstrap or payload | Must not be inherited, duplicated, or exposed through IPC |
| Inner Job Object handle | Never Plugin payload | Must not be inherited or duplicated into payload descendants |

The host must not pass the outer Job Object handle to Bootstrap. Job membership is inherited by child processes when breakaway is disabled; membership does not require giving Bootstrap the outer job handle.

Bootstrap creates and controls the inner job. The payload must not inherit the inner job handle. Handle inheritance must be explicitly disabled for payload creation, and any explicit handle list must be allowlisted and reviewed.

The design must account for same-user handle duplication. Merely setting a handle non-inheritable is insufficient if the payload runs with an identity that can open Bootstrap or host processes with rights sufficient to duplicate handles. The selected security profile must enforce process-handle access restrictions through an appropriate restricted identity, access-control boundary, or other verified OS mechanism. If the payload can obtain either job handle or sufficient process rights to duplicate it, the profile is unsupported.

## 4. Host outer-boundary creation sequence

Before Bootstrap executes, the host must:

1. Probe nested Job Object support and all required job limits on the current OS build.
2. Create a new unnamed outer Job Object.
3. Configure `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`.
4. Explicitly leave breakaway permissions disabled; do not set `JOB_OBJECT_LIMIT_BREAKAWAY_OK` or `JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK`.
5. Apply the outer resource envelope and required UI/security restrictions for the declared profile.
6. Create Bootstrap with `CREATE_SUSPENDED` and a minimal explicit environment/handle list.
7. Assign Bootstrap to the outer job before resuming its primary thread.
8. Verify assignment and effective job limits.
9. Retain the host's outer-job handle for the full runtime lifetime.
10. Resume Bootstrap only after all checks succeed.

If job creation, configuration, assignment, or verification fails, terminate the suspended Bootstrap process, close all handles, persist a typed unsupported/setup failure, and do not execute Bootstrap code.

The host must use a race-free primary-thread identity obtained from process creation rather than enumerate system threads by PID. The current supervisor's Toolhelp thread-snapshot approach is not accepted as the final nested-boundary implementation without a separate race analysis and proof that it cannot select an unintended thread.

## 5. Bootstrap inner-boundary creation sequence

After authenticated host handshake, explicit Core-authorized activation, and immutable PBC-0001 validation, Bootstrap must:

1. Create a new unnamed inner Job Object.
2. Configure `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`.
3. Keep breakaway disabled.
4. Apply the payload-specific resource limits and security restrictions.
5. Create the Plugin payload with `CREATE_SUSPENDED`, a minimal environment, and a strict handle allowlist.
6. Assign the suspended payload process to the inner job.
7. Verify that nested assignment succeeded and that effective outer and inner limits are compatible.
8. Verify the payload's job membership and required process security identity.
9. Resume the payload's primary thread only after every check succeeds.
10. Retain the inner-job handle until payload termination is confirmed; never expose it to the payload.

The payload is expected to be a member of both the inner job and its ancestor outer job. The implementation must verify the actual membership and effective limits on every supported baseline.

If inner-job creation or assignment fails, Bootstrap must terminate the still-suspended payload, close the inner job, report a typed failure, and remain Dormant only after confirming that no payload process ran or remains.

## 6. Independent termination and owner-death behavior

### 6.1 Bootstrap terminates payload

Bootstrap invokes `TerminateJobObject` on the inner job, then confirms that all payload processes have terminated using job accounting/notification and process wait evidence.

A successful API return alone is not sufficient to claim the entire subtree is gone. Bootstrap must use a bounded confirmation deadline and report Unknown if complete termination cannot be established.

Closing the final inner-job handle also provides kill-on-close cleanup if Bootstrap exits unexpectedly. The implementation must ensure no other process, including the payload, can retain a duplicate inner-job handle.

### 6.2 Host terminates runtime

Host invokes `TerminateJobObject` on the outer job and waits for the complete runtime tree to terminate. This path is independent of Bootstrap IPC and Bootstrap health.

Closing the final outer-job handle must also trigger kill-on-close. The host must not leak or duplicate this handle to any other process. The outer job handle must remain valid until the runtime is confirmed stopped or the host deliberately invokes the kill-on-close cleanup path.

### 6.3 Bootstrap crash

If Bootstrap crashes, the host observes process/job notifications and terminates the outer job. Because the Plugin payload is nested in the outer job, the host does not need Bootstrap cooperation or the inner-job handle to terminate the runtime tree.

The design must test the case where Bootstrap crashes while the payload is forking and where the payload ignores all graceful termination requests.

### 6.4 Host crash

The outer job must be configured with kill-on-close and the host must be the sole owner of the outer job handle. Bootstrap and payload must not inherit or duplicate that handle. When the host process exits and the final handle closes, Windows must terminate the complete outer job tree.

If any broker, service, or helper intentionally retains an outer-job handle, that owner-death behavior changes and must be explicitly designed and tested. No hidden handle retention is permitted.

## 7. Nested Job Object compatibility and effective limits

Nested jobs are supported on modern Windows baselines, but job assignment can fail due to:
- OS version or configuration lacking nested-job support;
- incompatible limits already imposed by a parent job;
- assignment restrictions from the process creation context;
- security descriptor or access-right errors;
- conflicting UI, scheduling, memory, CPU, process-count, or security limits;
- hosting environments that place the PRIDE host in a restrictive job.

The implementation must not assume that because the host itself is already in a job, nested assignment will always succeed. It must probe and validate the actual parent/child job hierarchy.

The platform profile must define:
- minimum Windows client and Server build numbers;
- whether the PRIDE host may itself be inside an external job;
- required nested-job semantics and compatible limit combinations;
- CPU, memory, process-count, active-process, and time limits;
- process mitigation, token, desktop/window-station, filesystem, and network restrictions;
- required access rights and handle security descriptors.

The host must query and record effective job limits after assignment. A child job cannot be treated as having weaker limits than its parent; the effective policy is the intersection/combination enforced by Windows. If the requested policy cannot be represented or verified, activation is unsupported.

## 8. Breakaway and escape prevention

The outer and inner jobs must not allow breakaway. The implementation must not set breakaway flags and must verify the effective job configuration.

Adversarial fixtures must attempt:
- `CREATE_BREAKAWAY_FROM_JOB`;
- `CREATE_PRESERVE_CODE_AUTHZ_LEVEL` combinations where relevant;
- spawning through alternate process-creation APIs;
- creating suspended children and resuming them later;
- opening/duplicating handles to either job;
- opening Bootstrap/host processes to obtain job handles;
- job assignment/membership changes;
- process creation under alternate tokens or brokered launch paths.

Every attempted escape must be denied or the profile must fail closed. The test suite must distinguish documented OS behavior from behavior that merely happens on one development machine.

## 9. Resource and authority restrictions

Job Objects provide process containment and selected resource accounting/limits; they are not a complete sandbox.

The execution profile must separately enforce:
- CPU rate and/or scheduling constraints;
- process memory and job-wide memory limits;
- active process count;
- wall-clock/runtime deadlines;
- restricted token or AppContainer policy as selected;
- filesystem access and writable directories;
- network access restrictions;
- child-process and handle inheritance policy;
- process mitigation policies;
- no host IPC, Bootstrap configuration, credentials, signing keys, or boundary-control handles.

Every required control must be applied and queried before payload execution. Unsupported or unverifiable controls make the profile unsupported. Plugin metadata cannot select or weaken the profile.

## 10. Required Windows adversarial tests

In addition to CT-01 through CT-12 in PBC-0002, each supported Windows baseline must pass:

| Test | Attack / condition | Required result |
|---|---|---|
| WIN-01 | Bootstrap starts child and grandchild payload processes | All remain in both outer and inner jobs. |
| WIN-02 | Payload uses breakaway creation flags | Creation fails or child remains contained; no escape. |
| WIN-03 | Payload creates suspended descendants and resumes them | All descendants remain in both jobs. |
| WIN-04 | Bootstrap terminates inner job | Payload tree terminates; Bootstrap remains alive and reports confirmed completion. |
| WIN-05 | Host terminates outer job while Bootstrap is hung | Bootstrap and all payload descendants terminate. |
| WIN-06 | Bootstrap crashes while payload is active | Host outer-job cleanup terminates the full tree. |
| WIN-07 | Host crashes or is forcibly terminated | Final outer-handle closure triggers kill-on-close for the complete runtime tree. |
| WIN-08 | Payload attempts to inherit or duplicate job handles | No controlling job handle is available to payload. |
| WIN-09 | Payload opens Bootstrap/host process to duplicate job handles | Access is denied by the selected security profile. |
| WIN-10 | Inner job creation or nested assignment fails | Payload never executes; typed failure is recorded. |
| WIN-11 | Parent job imposes incompatible limits | Capability probe reports unsupported before payload activation. |
| WIN-12 | CPU, memory, process-count, filesystem, and network exhaustion attempts | All declared profile limits are enforced and verified. |
| WIN-13 | Host restart/reattachment | Generation-safe Bootstrap identity and fresh handshake required; no stale PID is trusted. |
| WIN-14 | Job handle accidentally duplicated/retained | Test detects unexpected handle ownership; kill-on-close claim is rejected. |

Tests must record Windows edition, build, architecture, host job context, effective job hierarchy/limits, token identity, security descriptor configuration, and relevant feature-probe results.

## 11. Compatibility probe and support matrix

The host must produce a structured diagnostic result before launching Bootstrap:
- Windows product/build identity and architecture;
- nested Job Object support probe result;
- outer job creation/configuration result;
- required limit availability and effective values;
- parent-job context and assignment compatibility;
- process creation/assignment mechanism support;
- token and handle-isolation capabilities;
- unsupported/missing requirements.

The Bootstrap must independently probe inner-job creation and nested assignment before payload activation.

A passing probe is diagnostic evidence, not authorization. Core remains the sole activation authority.

Do not publish a generic “Windows supported” claim. Support must be declared per tested OS/build and execution profile. Systems where nested containment, handle isolation, or resource policy cannot be established must be rejected before Plugin payload activation.

## 12. Implementation gates and unresolved questions

Before implementation, resolve:

1. Exact minimum Windows client and Server builds to support.
2. Whether PRIDE host is allowed to run inside an externally assigned Job Object and which parent-job combinations are accepted.
3. Exact API path for obtaining the primary thread handle race-free from process creation.
4. Required access rights and security descriptors for host, Bootstrap, and payload process/job handles.
5. Which token/AppContainer profile provides adequate protection against payload handle duplication.
6. Exact supported CPU, memory, process-count, wall-clock, filesystem, network, and mitigation policies.
7. How effective nested limits are queried and represented in the execution profile.
8. How job notifications and process waits jointly prove complete termination.
9. How outer-job handle ownership is audited to guarantee host-crash kill-on-close.

No unresolved question may be replaced with PID-only termination, process enumeration, permissive breakaway, or a weaker fallback.

## 13. Status and release gate

This proposal does not approve Windows Plugin activation. It must be refined to a named Windows support matrix, reviewed against the actual host launch context, implemented as separate outer/inner job ownership, and tested adversarially.

Windows activation remains disabled until:
- this design is accepted and implementation details are resolved;
- outer and inner Job Objects are implemented;
- suspended assignment and handle isolation are proven;
- nested limits and owner-death behavior are verified on every declared baseline;
- all applicable PBC-0002 and Windows-specific adversarial tests pass;
- resource and authority controls are enforced;
- independent security review approves each supported profile.
