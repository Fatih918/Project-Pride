# Plugin Bootstrap Platform Containment Contract

**Contract:** PBC-0002  
**Version:** 1.0.0  
**Status:** Normative platform gate — implementation and adversarial verification pending  
**Related:** PLR-ADR-0008, PLR-ADR-0007, PLR-ADR-0006, PBC-0001

## 1. Purpose and non-goals

This contract defines the minimum process-containment properties required before a trusted PRIDE Bootstrap may create or supervise a Plugin payload.

It separates two independently controlled boundaries:

- **Runtime boundary (host-owned):** contains the Bootstrap and every process it creates. The host must be able to terminate this entire boundary for one RuntimeIdentity.
- **Payload boundary (Bootstrap-owned):** contains the Plugin payload and every descendant it creates. The Bootstrap must be able to terminate this boundary without terminating itself.

The payload boundary MUST be nested inside the runtime boundary. A process group, PID, process name, executable path, or cooperative shutdown request is not a containment boundary.

This contract is a security gate, not evidence that any OS currently satisfies it. It does not select a Linux or macOS sandbox implementation, does not implement the Bootstrap, and does not enable production Plugin execution.

## 2. Threat model

Assume the Plugin payload is hostile native code. It may:

- create arbitrary child and grandchild processes;
- ignore signals and graceful shutdown;
- fork/exec rapidly and race process enumeration;
- attempt to change process groups, sessions, namespaces, credentials, or job membership where permitted;
- attempt to retain or duplicate inherited handles, file descriptors, sockets, and configuration capabilities;
- crash, hang, exhaust allowed resources, or deliberately interfere with cleanup;
- exploit a host or Bootstrap crash to outlive its supervisor.

The containment design MUST NOT rely on Plugin cooperation, a PID snapshot, process-tree enumeration after launch, or cleanup code running successfully inside the payload.

The OS kernel and trusted host/Bootstrap binaries are in the trusted computing base. Kernel compromise and arbitrary host compromise are out of scope; ordinary payload privilege must not be sufficient to escape the assigned boundaries.

## 3. Required invariants

A platform/profile is eligible for activation only when tests establish every invariant below.

### 3.1 Nested ownership

1. The host creates the runtime boundary before the Bootstrap can execute untrusted code.
2. The Bootstrap is created inside that boundary.
3. The Bootstrap creates a distinct payload boundary before the payload's first instruction executes.
4. Every payload descendant is contained by the payload boundary and therefore also by the runtime boundary.
5. The payload cannot request or obtain breakaway from either boundary.
6. The payload cannot close, modify, or obtain the handles/capabilities used to control either boundary.
7. No payload-visible handle or descriptor grants access to the host control channel, Bootstrap configuration, or boundary-control capability.

### 3.2 Independent termination

- The Bootstrap can terminate all payload processes and descendants while remaining alive to report a confirmed result.
- The host can terminate the Bootstrap and all payload descendants even if the Bootstrap is hung, corrupted, or has crashed.
- Bootstrap crash, host crash, host IPC loss, and forced termination MUST NOT leave a payload process alive outside the host's ownership boundary.
- A successful termination result requires kernel-backed confirmation that the complete boundary is empty or terminated. A successful signal delivery or root-process exit alone is insufficient.
- If the OS cannot prove the result, the attachment state remains Unknown and activation/readiness is blocked.

### 3.3 Race-free assignment

Containment assignment MUST happen before untrusted payload code runs. There must be no interval in which the payload can spawn descendants outside the payload boundary.

The implementation MUST use an OS-supported suspended/pre-execution creation or equivalent atomic containment mechanism. Enumerating descendants and assigning them after payload startup is prohibited.

### 3.4 Authority and resource limits

Containment is not synonymous with a sandbox. Before activation, the platform profile MUST also enforce the resource and authority restrictions required by PLR-ADR-0008, including bounded CPU, memory, process count, wall-clock time, filesystem access, network access, and IPC authority.

A profile that proves process-tree termination but does not enforce its required resource/authority policy remains unsupported.

## 4. Platform requirements and support status

### 4.1 Linux

**Current status: NOT APPROVED for Plugin activation.**

The current Unix supervisor uses `setpgid` and signals the negative process-group ID. This is useful for cooperative process-group cleanup but does not prevent hostile code from creating a new session/process group or otherwise escaping. It does not satisfy this contract.

A Linux implementation proposal MUST identify and test kernel primitives that provide:

- a host-owned outer runtime boundary containing Bootstrap and payload;
- a nested payload-only boundary that Bootstrap can terminate independently;
- no unprivileged migration or escape from either boundary;
- race-free membership before payload execution;
- whole-subtree termination that includes descendants created concurrently with termination;
- host cleanup after Bootstrap crash;
- resource, filesystem, network, and syscall policy for the declared profile.

A cgroup v2 design may be evaluated, including delegated subtree ownership, `cgroup.kill`, controller availability, no-internal-process constraints, and host recovery after supervisor failure. Merely placing the process in a cgroup is not sufficient: the proposal must demonstrate that the Plugin cannot write membership controls, migrate itself, or escape, and that the Bootstrap can kill only its payload subtree.

Namespace and seccomp controls may be required for the declared threat model; they do not by themselves replace a reliable whole-subtree termination boundary.

The implementation MUST perform a runtime capability/profile probe before activation. Missing cgroup controllers, delegation, kernel features, permissions, or policy setup MUST produce an explicit unsupported result. No process-group fallback is permitted.

### 4.2 macOS

**Current status: NOT APPROVED for Plugin activation.**

The current Unix supervisor uses a dedicated process group and group signaling. A process group is not a hostile-code containment boundary and does not satisfy this contract.

A macOS implementation proposal MUST identify supported OS primitives and a deployment/signing model that can guarantee:

- host-owned outer runtime containment of Bootstrap and descendants;
- independently terminable payload containment nested inside the runtime boundary;
- prevention of payload escape and authority/handle inheritance;
- race-free assignment before payload execution;
- complete descendant termination after Bootstrap or host failure;
- resource, filesystem, network, and IPC policy enforcement.

The proposal MUST distinguish documented, supported platform APIs from deprecated, private, entitlement-dependent, or best-effort mechanisms. It MUST include a compatibility matrix for each supported macOS release and deployment profile.

If the required guarantees cannot be established with supported APIs for a profile, that profile remains unsupported. Process groups, process enumeration, PID tracking, or a cooperative helper are not acceptable substitutes.

### 4.3 Windows

**Current status: PARTIAL PRIMITIVE EXISTS; NESTED BOOTSTRAP CONTAINMENT NOT YET APPROVED.**

The current supervisor creates a Job Object with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, starts the process suspended, assigns it to the Job Object, and only then resumes its primary thread. Existing tests exercise termination of a worker and a child process.

That implementation is not yet proof of the required two-level Bootstrap/payload boundary.

The target design MUST use:

- a host-owned outer Job Object for the Bootstrap and all descendants;
- a distinct nested Job Object for the Plugin payload and its descendants;
- `KILL_ON_JOB_CLOSE` semantics for both boundaries;
- breakaway disabled and no payload access to either controlling Job Object handle;
- suspended/pre-execution assignment before Bootstrap and payload code can create descendants;
- proof that Bootstrap can terminate/close the inner payload Job Object without terminating itself;
- proof that the host can terminate/close the outer Job Object and all nested descendants after Bootstrap failure;
- verification of nested Job Object behavior and relevant restrictions on every declared Windows baseline.

The implementation MUST explicitly handle systems where nested Job Objects or required limits cannot be established. Such systems MUST be reported unsupported before payload activation. No PID-only or weaker Job Object fallback is permitted.

### 4.4 Other platforms

Any platform not explicitly listed in a tested support matrix is unsupported for Plugin runtime activation. A generic Unix implementation MUST NOT imply Linux/macOS support equivalence.

## 5. Required adversarial verification suite

Each supported OS/profile MUST pass the following tests using purpose-built native adversarial fixtures, not only shell utilities or cooperative test workers.

| ID | Attack / failure | Required assertion |
|---|---|---|
| CT-01 | Payload forks child and grandchild | Both boundaries contain every descendant; inner termination removes all payload processes. |
| CT-02 | Payload creates a new session/process group | Payload remains contained; it cannot escape either boundary. |
| CT-03 | Payload forks continuously during termination | No descendant survives; termination is bounded or returns Unknown without claiming success. |
| CT-04 | Payload attempts boundary breakaway/migration | OS rejects the attempt; process remains in the assigned boundary. |
| CT-05 | Bootstrap crashes while payload is active | Host outer-boundary cleanup terminates payload and descendants. |
| CT-06 | Host crashes while Bootstrap and payload are active | OS close/owner-death semantics terminate the complete runtime tree, or the profile is unsupported. |
| CT-07 | Bootstrap terminates payload | Payload tree exits while Bootstrap remains alive and can report confirmed completion. |
| CT-08 | Payload inherits/duplicates handles or descriptors | Payload cannot access host IPC, configuration, credentials, or boundary-control handles. |
| CT-09 | Race during process creation and assignment | No payload instruction executes before inner containment is established. |
| CT-10 | Nested boundary setup fails | Payload is never started; host records a typed failure/Unknown outcome as appropriate. |
| CT-11 | Resource exhaustion attempts | Configured CPU, memory, process, wall-clock, filesystem, and network policies are enforced. |
| CT-12 | Reattachment after host restart | Host verifies generation-safe Bootstrap identity and fresh authenticated handshake; no stale PID or attachment is trusted. |

Tests MUST record the OS version, kernel/build, architecture, security profile, required privileges/entitlements, and relevant feature-probe results. A passing result on one OS version or privilege profile MUST NOT be generalized to another.

## 6. Runtime capability negotiation and fail-closed behavior

The host MUST resolve a named, versioned execution profile from host-owned configuration. Plugin metadata cannot select or weaken the profile.

Before launching the Bootstrap, the host MUST verify that the required outer-boundary primitives and policy are available. Before creating the payload, the Bootstrap MUST verify that the nested payload boundary and all required policy controls are available.

The capability probe MUST return a structured result containing:
- platform and OS build identity;
- execution profile ID and version;
- required primitive/limit availability;
- effective boundary configuration;
- unsupported/missing requirements.

The result is diagnostic evidence, not an authorization grant. Core remains the sole activation authority.

Any missing, unknown, or unverified requirement MUST fail closed. Unsupported profiles MUST NOT launch the payload. There is no fallback to process groups, PID enumeration, best-effort cleanup, or Plugin-cooperative shutdown.

## 7. Relationship to current implementation

The existing `runtimeprocess/process_unix.go` process-group implementation is retained only as a development/runtime-process primitive and MUST NOT be represented as satisfying production Bootstrap containment.

The existing Windows Job Object implementation is a starting primitive for the outer/worker boundary, not proof of nested Bootstrap/payload containment. It must be redesigned and tested against the two-level ownership model.

This contract does not authorize deleting existing tests or weakening existing process supervision. New containment implementations must preserve current identity, lifecycle, IPC, bounded-output, and confirmed-reaping invariants.

## 8. Release gate

A platform/profile may be marked supported only after:
1. its implementation design is accepted and references supported OS APIs;
2. the outer and inner boundaries are implemented;
3. all CT-01 through CT-12 tests pass on the declared OS/profile matrix;
4. resource and authority controls are enforced and tested;
5. crash, disconnect, reattachment, and adversarial E2E tests pass;
6. independent review confirms no weaker fallback path is reachable.

Until then, production Plugin payload activation remains disabled as required by PLR-ADR-0008.