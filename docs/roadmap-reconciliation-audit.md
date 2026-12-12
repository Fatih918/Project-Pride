# PRIDE Roadmap Reconciliation Audit

> **Reviewed:** 2026-12-12  
> **Base:** `main` at the start of this audit  
> **Purpose:** Reconcile roadmap claims with repository structure, merged PR state, and available CI/acceptance evidence. This is a repository-level milestone audit, not a line-by-line security or code-quality review of every package.

## 1. Audit method and status vocabulary

The audit inspected:

- The root `roadmap.md`.
- `Modules/AI_Module/roadmap.md` and its capability support matrix.
- `Modules/Plugin_Module/roadmap.md` and the Module's current directory structure.
- Root `Modules/`, `sdks/`, `contracts/`, architecture ADRs, and platform specification tree.
- Relevant merged PR metadata and available GitHub Actions workflow results.

Statuses must not be collapsed into one checkbox:

| Status | Meaning |
|---|---|
| **Implemented** | The relevant source or contract implementation exists. |
| **Tested** | Automated tests cover the stated behavior. |
| **Verified** | The stated acceptance was actually executed; identify fake, local-live, or external-live scope. |
| **Merged** | The change is present in the target branch. |
| **Deferred / Not started** | No implementation is present, or the work is deliberately sequenced behind a named dependency. |

A PR merged with a green CI run is not automatically proof of live external-provider behavior, full platform readiness, or production deployment acceptance.

## 2. Repository inventory

The current repository has two implementation directories under `Modules/`:

- `Modules/AI_Module`
- `Modules/Plugin_Module`

The current `sdks/` tree contains:

- `sdks/ai`
- `sdks/plugin`
- SDK specification/documentation, including Memory SDK contract documents.

The repository also contains:

- Memory Module, Memory SDK, Storage, and Capability specifications.
- Core specifications for Task Tree, Execution Plan, Context Builder, Planning, Executor, Capability Registry, Permission Manager, Event Bus, and related concerns.
- ADR-015 and ADR-016.
- Host Workload Identity Provisioning Contract v1 and Linux systemd Host Process Authentication specification.

The following do **not** currently have implementation Module directories or dedicated implementation roadmaps in the repository tree:

| Area | Existing artifacts | Implementation status |
|---|---|---|
| Memory | Module, SDK, capability, and storage specifications; SDK contract document | Module and SDK implementation not started |
| MCP | Architectural placement in project direction only | Dedicated MCP Module and protocol implementation not started |
| Core | Extensive Core specifications and architecture decisions | Core implementation module not started |
| Host | Workload identity contract and Linux process-authentication design | Canonical Host executable/composition and identity runtime not started |
| Interfaces | Interface/terminal architecture specifications and ADRs | Interface implementation not started |

These are intentional dependency-gated omissions, not evidence that the repository accidentally lost implementation files. Memory and its SDK are prerequisites to Core production integration; Core and minimum Module contracts precede canonical Host composition; interfaces consume Host rather than becoming another orchestration root. MCP remains a separate integration lane and must not be hidden inside Plugin Module.

## 3. AI Module and SDK findings

### Merged implementation and evidence

| Scope | Evidence | Reconciled status |
|---|---|---|
| Persistent Gemini runtime composition | PR #243 merged | Implemented + merged; external live execution is a separate open gate |
| Public SDK Server → AI Module → Gemini adapter deterministic path | PR #244 merged; fake provider | Tested + merged; not live Gemini evidence |
| SDK ↔ Module mTLS and exact SPIFFE authorization | PRs #245–246 merged | Implemented + tested + merged |
| Authenticated SDK ingress | PR #247 merged | Implemented + tested + merged |
| Host workload identity ownership decision and provisioning contract | ADR-016 / PR #248; contract / PR #249 | Decision and protocol contract accepted; Host runtime not implemented |
| Host Linux systemd process-authentication design | PR #250 merged | Design/specification only; not Host runtime |
| Graceful shutdown and health/readiness | PRs #251–252 merged | Implemented + tested + merged |
| Message/metadata ceilings and caller deadline/cancellation propagation | PRs #253–254 merged | Implemented + tested + merged |
| Concrete Ollama provider and deterministic SDK E2E | PRs #255–256 merged; CI #53 passed | Implemented + tested + merged |
| Live local Ollama SDK E2E | PR #257 merged; CI #56 passed; user-run local acceptance recorded in PR #258 | Locally live-verified for the tested `qwen3:1.7b` setup; not a general hardware/runtime guarantee |
| Concrete OpenAI Responses API provider and deterministic SDK E2E | PR #259 merged; PR-head CI #63 and merge CI #64 passed | Implemented + tested + merged; no live OpenAI API evidence |
| OpenAI acceptance evidence documentation | PR #260 merged | Documentation merged; live API test deliberately not run because it may incur charges |
| Shared adapter-boundary error normalization | PR #261 merged; merge workflow run 48960017422 completed successfully | Implemented + tested + merged; provider conformance remains incomplete |

### Remaining AI gates

The following are still open and must not be marked complete merely because the provider adapters or shared normalizer exist:

- Reusable Generation v1 conformance fixtures applied to each concrete provider.
- Equivalent validation, output semantics, metadata, and provider-specific error classification.
- Cross-provider cancellation, timeout, cleanup, and lifecycle conformance.
- Live Gemini SDK → Module → provider acceptance.
- Live OpenAI acceptance remains optional and must not be run without explicit approval because it can incur API charges.
- Operational master-key provisioning, permissions, rotation, recovery, backup/restore, and secret-redaction policy.
- Host-owned certificate issuance, trust-root lifecycle, workload registration, and rotation runtime.
- Broader capability coverage: embedding, image, conversation, vision, audio, structured output, tool calling, and streaming are not established by the current Generation v1 implementation.

The current AI capability is narrowly `text.generate`. Ollama has local-live evidence for the tested setup; OpenAI has deterministic fake-HTTP E2E; Gemini has deterministic fake-provider E2E but no recorded live verification. None of these facts alone proves full AI Module production readiness.

## 4. Plugin Module findings

The Plugin Module roadmap remains structurally consistent with the implementation boundaries found in the current repository. The review does not promote its milestones.

| Milestone | Current reconciled state |
|---|---|
| M1 — Domain, registry, installation, trust | Foundation scope marked complete in the Module roadmap; production distribution/trust-service operations remain separate hardening |
| M2 — Capability contracts and dependency evaluation | Foundation scope marked complete |
| M3 — Lifecycle/runtime process foundations | In progress; individual ports, supervisor, IPC and attachment primitives exist, but Host composition, reattachment integration, and crash/restart evidence remain |
| M4 — Bootstrap Protocol v2 | In progress; framing, handshake/session sequencing, dispatcher and dispatcher-level adversarial tests exist; Host lifecycle integration and end-to-end adversarial coverage remain |
| M5 — OS-enforced containment | In progress; substantial Linux systemd/cgroup v2 and owner-death recovery primitives exist through PR #233; installer integration and real systemd/cgroup smoke/crash-recovery E2E remain. Windows containment is not implemented; macOS feasibility/limitations are documented, not native containment implementation |
| M6 — Host composition and end-to-end integration | Pending; no production Host composition or complete install-to-recovery end-to-end lifecycle |

Important boundary: Linux root Host and systemd evidence does not imply desktop-mode, Windows, or macOS readiness. Plugin Bootstrap and Payload must remain unprivileged; activation remains fail-closed until authorization, lifecycle, and OS containment gates are proven.

The Plugin roadmap's previous review date was stale; this reconciliation updates its review date without changing milestone completion claims.

## 5. Documentation drift found and corrected in this branch

1. Root roadmap baseline was dated 2026-12-10 and still described Ollama/OpenAI providers and transport hardening as pending. It now records PRs #253–261 and the remaining AI conformance/operational gates.
2. Root AI transport checkboxes incorrectly left message/metadata ceilings and deadline/cancellation propagation pending. They now reference PRs #253–254 as merged.
3. AI roadmap status still described PR #259 work as “this branch” and its header described PR #261 error normalization as branch-local. These references now identify merged PRs and CI evidence.
4. AI capability matrix still described the shared adapter error normalizer as being introduced. It now records PR #261 as merged and explicitly limits the claim to adapter-boundary evidence.
5. Plugin roadmap review date was updated to 2026-12-12. Its M3–M6 incomplete acceptance gates were preserved.

## 6. Intentionally deferred work versus stale documentation

**Intentionally deferred / not started:**

- Memory Module + Memory SDK implementation.
- Dedicated MCP Module implementation.
- Core implementation module.
- Canonical Host executable/composition and Host-owned workload identity runtime.
- Terminal/basic interface and richer UI/API clients.
- Plugin M3–M6 integration and platform-specific containment completion.
- Live Gemini and OpenAI acceptance (OpenAI live test deliberately remains opt-in).

**Previously stale documentation, now corrected in this branch:**

- AI transport ceilings and caller cancellation/deadline propagation.
- Concrete Ollama and OpenAI provider status.
- OpenAI deterministic SDK E2E and CI evidence.
- Shared provider adapter error normalization.
- Plugin roadmap review date.

## 7. Follow-up order

1. Finish AI shared Generation v1 provider conformance; keep it distinct from the already-merged adapter error normalizer.
2. Complete the Memory domain/SDK contract and implement the Memory foundation with persistence/retrieval tests.
3. Establish MCP Module scope and protocol/capability authorization contracts as an independent integration lane.
4. Build Core foundation only against stable public Module/SDK contracts.
5. Compose the canonical Host after Core and minimum Module lifecycle contracts are real; implement Host-owned workload identity at that stage.
6. Start terminal/basic interface as a Host client, then richer interfaces.
7. Continue Plugin M3–M6 as a parallel security/runtime lane, requiring platform-specific evidence before making support claims.

## 8. Audit limitations

This audit verified repository structure, roadmap/document contents, merged PR metadata, and the cited GitHub Actions results. It did not execute the complete Go test suites locally, perform a fresh line-by-line review of every implementation package, run live Gemini/OpenAI API calls, or run real systemd/Windows/macOS deployment acceptance. The statuses above are bounded to the evidence stated in each row; missing evidence remains open rather than being inferred.
