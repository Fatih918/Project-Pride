# macOS Plugin Runtime Containment Feasibility

**Review:** MRC-0001  
**Version:** 1.0.0  
**Status:** Decision proposal — macOS native Plugin activation NOT APPROVED  
**Related:** PBC-0002, PBC-0001, PLR-ADR-0008, macOS Runtime Process Identity Adapter

## 1. Executive decision

The currently identified, documented macOS mechanisms do not establish the two independently owned, nested process-containment boundaries required by PBC-0002 for hostile native Plugin code.

**Decision proposal: macOS is unsupported for native Plugin payload activation in the initial production profile.** The host may continue to build, install, inspect, verify, and manage Plugin metadata on macOS. It may also run trusted PRIDE development/runtime components that do not execute an untrusted native Plugin payload. This document does not approve such payload activation.

This is a deliberate fail-closed platform decision, not a claim that macOS cannot sandbox applications. macOS provides meaningful application sandboxing, XPC privilege separation, process lifecycle management, and Endpoint Security monitoring. The reviewed public mechanisms do not, by themselves, prove both:
1. a host-owned outer boundary that reliably terminates Bootstrap and every descendant after host failure; and
2. a separately Bootstrap-owned inner boundary that terminates every payload descendant without terminating Bootstrap.

No combination is accepted based on assumption, process enumeration, process groups, or cooperative cleanup.

## 2. Required contract

PBC-0002 defines a hostile native payload threat model. The macOS profile must provide:

- nested outer Runtime and inner Payload boundaries with distinct owners;
- race-free payload assignment before its first instruction can execute;
- prevention of payload escape, boundary-control access, and authority inheritance;
- independent, complete termination of the payload tree by Bootstrap;
- complete termination of Bootstrap and all descendants by Host, including after Bootstrap failure;
- kernel-backed confirmation of termination;
- enforced resource, filesystem, network, and IPC restrictions;
- a named OS/build and deployment/signing compatibility profile;
- adversarial verification equivalent to CT-01 through CT-12.

A process group, PID list, process name, executable identity, or signal sent to one process is not a boundary.

## 3. Reviewed macOS mechanisms

### 3.1 App Sandbox and child inheritance

Apple documents App Sandbox as an application security mechanism. A child process launched by a sandboxed application can inherit the parent's sandbox. Apple also documents that XPC services are the preferred privilege-separation mechanism when a helper needs a different sandbox configuration.

Relevant documentation:
- App Sandbox inheritance: https://developer.apple.com/library/archive/documentation/Miscellaneous/Reference/EntitlementKeyReference/Chapters/EnablingAppSandbox.html
- Foundation Process behavior: https://developer.apple.com/documentation/foundation/process

**Finding:** App Sandbox can reduce the authority available to a process and its inherited children. XPC can separate helper-process authority. Neither cited contract establishes a nested, independently owned, kernel-enforced process-tree termination boundary with the required owner-death semantics. Inherited sandbox restrictions do not provide Bootstrap with a proven way to kill all hostile payload descendants while remaining alive. A distinct XPC service sandbox is not proof that arbitrary descendants are all terminated when the service is stopped.

**Disposition:** Useful as a future authority-restriction layer, but insufficient as the PBC-0002 containment primitive.

### 3.2 launchd jobs and service lifecycle

Apple documents launchd as the system and per-user service manager. Its job model supports service activation, supervision, and lifecycle events. The documented daemon guidance describes launchd sending SIGTERM during shutdown and imposes lifecycle requirements on managed daemons.

Relevant documentation:
- Daemon lifecycle: https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/Lifecycle.html
- Creating launch daemons and agents: https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/CreatingLaunchdJobs.html

**Finding:** launchd is a supported service-management facility, but the reviewed public job contract does not establish a nested per-runtime/per-payload process-tree boundary with independently controlled owners, race-free descendant membership, or guaranteed forced termination of every descendant. A launchd label identifies a job; it is not evidence that every process a hostile payload can create remains in a killable nested boundary. SIGTERM delivery is not confirmed whole-tree termination.

**Disposition:** May be evaluated for trusted host/bootstrap service lifecycle and crash recovery, but it is not accepted as the required outer or inner containment primitive without additional documented guarantees and adversarial proof.

### 3.3 Endpoint Security

Apple documents Endpoint Security as a system-extension API for monitoring and authorizing security-relevant events, including process execution and fork events. The Endpoint Security client entitlement must be requested from Apple; deployment involves a signed system extension and user/system approval requirements.

Relevant documentation:
- Endpoint Security: https://developer.apple.com/documentation/endpointsecurity
- Endpoint Security entitlement: https://developer.apple.com/documentation/BundleResources/Entitlements/com.apple.developer.endpoint-security.client
- Monitoring system events: https://developer.apple.com/documentation/endpointsecurity/monitoring-system-events-with-endpoint-security
- System Extensions: https://developer.apple.com/documentation/SystemExtensions

**Finding:** Endpoint Security may provide valuable visibility and event authorization. It is not documented as a process-container ownership API or a primitive for atomically assigning a process and all future descendants to nested kill-on-owner-death boundaries. Event monitoring/authorization is not equivalent to containment. Its entitlement and system-extension deployment requirements also make it a material product distribution dependency.

**Disposition:** Not accepted as a substitute for process containment. Do not make Endpoint Security a required dependency for the initial macOS profile.

### 3.4 sandbox_init and private/best-effort mechanisms

The legacy `sandbox_init` API is deprecated; the documented direction is App Sandbox. Private Seatbelt interfaces, undocumented profile behavior, undocumented launchd internals, PID enumeration, process-group signaling, and polling-based cleanup are not acceptable foundations for a security guarantee.

Reference:
- Deprecated sandbox_init manual: https://man.freebsd.org/cgi/man.cgi?apropos=0&manpath=macOS+26.7&query=sandbox_init&sektion=3

**Disposition:** Explicitly rejected for this design. Do not build a production containment implementation on deprecated or private APIs.

## 4. Feasibility conclusion

| PBC-0002 requirement | Reviewed mechanism | Result |
|---|---|---|
| Restrict process authority | App Sandbox / XPC | Partial security control; not process-tree containment |
| Host-owned outer runtime tree | launchd / App Sandbox | Not proven |
| Bootstrap-owned nested payload tree | XPC / inherited App Sandbox | Not proven |
| Race-free descendant membership | Reviewed public APIs | Not established |
| Bootstrap kills complete payload tree but survives | Reviewed public APIs | Not established |
| Host kills complete runtime tree after Bootstrap failure | launchd / reviewed public APIs | Not established |
| Prevent hostile payload escape | App Sandbox | Potentially useful restriction; complete PBC-0002 proof absent |
| Resource controls across all descendants | Reviewed public APIs | Not established as a complete profile |
| Monitoring fork/exec activity | Endpoint Security | Available with entitlement; monitoring is not containment |

The conclusion is **NOT FEASIBLE TO APPROVE with the reviewed public mechanisms and current repository architecture**. This is not a universal claim that no future macOS architecture could satisfy the contract. A future proposal must identify a supported, distributable primitive or trusted broker architecture and demonstrate every required invariant. It must not downgrade PBC-0002.

## 5. Initial macOS support profile

For the initial production profile:

- Native Plugin payload activation: **UNSUPPORTED**.
- Trusted PRIDE host and non-payload development components: may run subject to their own platform support and security requirements.
- Plugin installation, artifact verification, metadata/catalog operations: not blocked by this decision.
- macOS process identity adapter: remains an identity-observation component only; it does not imply runtime containment support.
- Existing Unix process-group supervisor: development-only process supervision; it MUST NOT be represented as hostile-payload containment.
- No automatic fallback to process groups, PID enumeration, process-name matching, signal fan-out, XPC shutdown requests, or cooperative Plugin exit.
- Host/Core MUST receive an explicit unsupported-platform result before any native payload process is created.

No macOS minimum version or build is declared supported by this proposal. A future support proposal must name exact macOS release/build and architecture combinations, signing/notarization requirements, entitlements, installation/approval flow, privilege model, and update/recovery behavior.

## 6. Reconsideration gate

A future macOS proposal may be reviewed only if it supplies:

1. A documented, supported API and distribution model for the host-owned outer boundary.
2. A distinct Bootstrap-owned inner boundary nested within the outer boundary.
3. Race-free process creation/assignment before payload execution.
4. Kernel-backed proof that Bootstrap can terminate every payload descendant while remaining alive.
5. Kernel-backed proof that Host can terminate Bootstrap and every descendant after Bootstrap hangs or crashes.
6. Proof that hostile payload code cannot escape, migrate, or obtain boundary-control capabilities.
7. Enforced CPU, memory, process-count, wall-clock, filesystem, network, and IPC policy for the declared profile.
8. A precise OS/build/architecture/signing/entitlement/privilege support matrix.
9. Purpose-built native adversarial tests for MAC-01 through MAC-12.
10. Evidence that failure to establish any requirement prevents payload creation and cannot select a weaker fallback.

A proposal relying on a privileged broker or system extension must additionally document installation consent, privilege separation, broker authentication, update/uninstall behavior, host-crash cleanup, and the security consequences of broker compromise. It must not assume that a privileged broker automatically solves nested process-tree ownership.

## 7. macOS adversarial test plan

These tests are required before any future macOS support approval. They map directly to PBC-0002 CT-01 through CT-12.

| ID | Scenario | Required assertion |
|---|---|---|
| MAC-01 | Payload forks child and grandchild | Inner boundary contains and terminates all descendants |
| MAC-02 | Payload creates new process group/session | It cannot escape either boundary |
| MAC-03 | Payload forks continuously during termination | No descendant survives; otherwise outcome is Unknown and activation is blocked |
| MAC-04 | Payload attempts boundary escape or authority migration | Kernel/policy rejects the attempt |
| MAC-05 | Bootstrap crashes while payload is active | Host outer-boundary cleanup terminates the entire payload tree |
| MAC-06 | Host crashes while Bootstrap and payload are active | Owner-death cleanup terminates the complete runtime tree |
| MAC-07 | Bootstrap terminates payload | Entire payload tree exits while Bootstrap remains alive |
| MAC-08 | Payload probes inherited descriptors, Mach services, and process-control rights | No host IPC, credentials, configuration, or boundary-control authority is available |
| MAC-09 | Process creation/containment race | No payload instruction executes before inner policy and containment are effective |
| MAC-10 | Inner or outer boundary setup fails | Payload is never started; failure is typed and fail-closed |
| MAC-11 | Resource exhaustion and policy escape attempts | Declared resource and authority limits are enforced across descendants |
| MAC-12 | Host restart and attachment revalidation | Stale PID/process identity cannot restore activation; fresh authentication and Core authorization remain required |

Every result must record macOS product version, build, architecture, hardware/virtualization context, signing identity, entitlements, provisioning profile, user approvals, privileges, and effective policy. Results from one build or distribution path do not generalize to another.

## 8. Implementation consequences

- Do not modify `runtimeprocess/process_unix.go` to imply stronger macOS containment.
- Do not enable native Plugin payload activation on macOS.
- Preserve the macOS process identity adapter and authenticated IPC transport as separate primitives; neither is containment proof.
- Expose an explicit unsupported capability/profile outcome through the future host platform-capability probe.
- Keep the production activation gate disabled under PLR-ADR-0008.
- Revisit only with a new design review that satisfies Section 6; do not weaken PBC-0002 to obtain nominal platform coverage.

## 9. References

1. Apple Developer Documentation — App Sandbox inheritance: https://developer.apple.com/library/archive/documentation/Miscellaneous/Reference/EntitlementKeyReference/Chapters/EnablingAppSandbox.html
2. Apple Developer Documentation — Foundation Process: https://developer.apple.com/documentation/foundation/process
3. Apple Developer Documentation — Daemon lifecycle: https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/Lifecycle.html
4. Apple Developer Documentation — Creating launch daemons and agents: https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/CreatingLaunchdJobs.html
5. Apple Developer Documentation — Endpoint Security: https://developer.apple.com/documentation/endpointsecurity
6. Apple Developer Documentation — Endpoint Security entitlement: https://developer.apple.com/documentation/BundleResources/Entitlements/com.apple.developer.endpoint-security.client
7. Apple Developer Documentation — Monitoring system events with Endpoint Security: https://developer.apple.com/documentation/endpointsecurity/monitoring-system-events-with-endpoint-security
8. Apple Developer Documentation — System Extensions: https://developer.apple.com/documentation/SystemExtensions
9. macOS manual — sandbox_init (deprecated): https://man.freebsd.org/cgi/man.cgi?apropos=0&manpath=macOS+26.7&query=sandbox_init&sektion=3
