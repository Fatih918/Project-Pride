//go:build linux

package linux

import "testing"

func availableEvidence(detail string) Evidence {
	return Evidence{State: EvidenceAvailable, Detail: detail}
}

func unavailableEvidence(detail string) Evidence {
	return Evidence{State: EvidenceUnavailable, Detail: detail}
}

func completeSystemdDiscovery() Report {
	controllers := map[string]Evidence{}
	for _, name := range requiredControllers {
		controllers[name] = availableEvidence("verified for test")
	}
	return Report{
		DeploymentMode:       DeploymentSystemdService,
		CgroupV2:             availableEvidence("verified for test"),
		CgroupPath:           availableEvidence("/sys/fs/cgroup/system.slice/pride-host.service"),
		Controllers:          controllers,
		CgroupKill:           availableEvidence("verified for test"),
		DiscoveryOnly:        true,
		ActivationAuthorized: false,
	}
}

func completeSystemdEvidence() SystemdEvidence {
	return SystemdEvidence{
		UnitIdentity:               availableEvidence("verified unit identity"),
		DelegateEnabled:            availableEvidence("verified Delegate=yes"),
		DelegatedControllers:        availableEvidence("verified controller delegation"),
		OuterBoundaryOwnership:     availableEvidence("verified Host ownership"),
		InnerBoundaryDelegation:    availableEvidence("verified Bootstrap subtree delegation"),
		PreExecutionPlacement:      availableEvidence("verified atomic placement"),
		OwnerDeathCleanup:          availableEvidence("verified manager cleanup"),
		PayloadControlIsolation:    availableEvidence("verified payload cannot modify controls"),
		ResourceAndAuthorityPolicy: availableEvidence("verified policy readback"),
	}
}

func TestEvaluateSystemdFeasibilityRequiresEveryContainmentGate(t *testing.T) {
	assessment, err := EvaluateSystemdFeasibility(completeSystemdDiscovery(), completeSystemdEvidence())
	if err != nil {
		t.Fatal(err)
	}
	if assessment.State != FeasibilityReady {
		t.Fatalf("state = %q, blockers=%v unverified=%v", assessment.State, assessment.BlockingRequirements, assessment.UnverifiedRequirements)
	}
	if assessment.ActivationAuthorized {
		t.Fatal("feasibility assessment must never authorize runtime activation")
	}
	if len(assessment.BlockingRequirements) != 0 || len(assessment.UnverifiedRequirements) != 0 {
		t.Fatalf("unexpected outstanding requirements: %+v", assessment)
	}
}

func TestEvaluateSystemdFeasibilityTreatsUnknownAsInsufficientEvidence(t *testing.T) {
	evidence := completeSystemdEvidence()
	evidence.OwnerDeathCleanup = Evidence{State: EvidenceUnknown, Detail: "not yet tested"}

	assessment, err := EvaluateSystemdFeasibility(completeSystemdDiscovery(), evidence)
	if err != nil {
		t.Fatal(err)
	}
	if assessment.State != FeasibilityInsufficient {
		t.Fatalf("state = %q, want insufficient evidence", assessment.State)
	}
	if len(assessment.UnverifiedRequirements) != 1 || assessment.UnverifiedRequirements[0] != "manager-owner-death-cleanup" {
		t.Fatalf("unverified requirements = %v", assessment.UnverifiedRequirements)
	}
	if assessment.ActivationAuthorized {
		t.Fatal("unknown owner-death cleanup must never authorize activation")
	}
}

func TestEvaluateSystemdFeasibilityTreatsUnavailableAsBlocked(t *testing.T) {
	evidence := completeSystemdEvidence()
	evidence.DelegateEnabled = unavailableEvidence("unit is not delegated")

	assessment, err := EvaluateSystemdFeasibility(completeSystemdDiscovery(), evidence)
	if err != nil {
		t.Fatal(err)
	}
	if assessment.State != FeasibilityBlocked {
		t.Fatalf("state = %q, want blocked", assessment.State)
	}
	if len(assessment.BlockingRequirements) != 1 || assessment.BlockingRequirements[0] != "systemd-delegate" {
		t.Fatalf("blocking requirements = %v", assessment.BlockingRequirements)
	}
}

func TestEvaluateSystemdFeasibilityRejectsDesktopDiscovery(t *testing.T) {
	discovery := completeSystemdDiscovery()
	discovery.DeploymentMode = DeploymentDesktop
	if _, err := EvaluateSystemdFeasibility(discovery, completeSystemdEvidence()); err == nil {
		t.Fatal("desktop discovery must not be evaluated as systemd service profile")
	}
}

func TestEvaluateSystemdFeasibilityRejectsAuthorizingDiscoveryInput(t *testing.T) {
	discovery := completeSystemdDiscovery()
	discovery.ActivationAuthorized = true
	if _, err := EvaluateSystemdFeasibility(discovery, completeSystemdEvidence()); err == nil {
		t.Fatal("authorizing discovery input must be rejected")
	}
}

func TestEvaluateSystemdFeasibilityRequiresCgroupAndControllerEvidence(t *testing.T) {
	discovery := completeSystemdDiscovery()
	discovery.Controllers["memory"] = unavailableEvidence("controller not delegated")

	assessment, err := EvaluateSystemdFeasibility(discovery, completeSystemdEvidence())
	if err != nil {
		t.Fatal(err)
	}
	if assessment.State != FeasibilityBlocked {
		t.Fatalf("state = %q, want blocked", assessment.State)
	}
	if len(assessment.BlockingRequirements) != 1 || assessment.BlockingRequirements[0] != "controller-memory" {
		t.Fatalf("blocking requirements = %v", assessment.BlockingRequirements)
	}
}
