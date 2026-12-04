//go:build linux

package linux

import (
	"errors"
	"fmt"
)

const SystemdDelegatedProfileV1 = "pride-linux-systemd-delegated-v1"

type FeasibilityState string

const (
	FeasibilityReady        FeasibilityState = "ready-for-implementation"
	FeasibilityBlocked      FeasibilityState = "blocked"
	FeasibilityInsufficient FeasibilityState = "insufficient-evidence"
)

// SystemdEvidence is supplied only by trusted Host/service-manager integration.
// These fields describe independently verified facts, not configuration intent.
// Plugin metadata and runtime requests must never populate this structure.
type SystemdEvidence struct {
	UnitIdentity               Evidence
	DelegateEnabled            Evidence
	DelegatedControllers       Evidence
	OuterBoundaryOwnership     Evidence
	InnerBoundaryDelegation    Evidence
	PreExecutionPlacement      Evidence
	OwnerDeathCleanup          Evidence
	PayloadControlIsolation    Evidence
	ResourceAndAuthorityPolicy Evidence
}

// FeasibilityAssessment is diagnostic. A ready result means the named profile
// has enough evidence to proceed to implementation and adversarial testing;
// it is not a runtime activation authorization.
type FeasibilityAssessment struct {
	ProfileID              string
	State                  FeasibilityState
	BlockingRequirements   []string
	UnverifiedRequirements []string
	ActivationAuthorized   bool
}

var ErrInvalidSystemdEvidence = errors.New("invalid systemd containment evidence")

type systemdRequirement struct {
	name     string
	evidence Evidence
}

func EvaluateSystemdFeasibility(discovery Report, evidence SystemdEvidence) (FeasibilityAssessment, error) {
	if discovery.DeploymentMode != DeploymentSystemdService {
		return FeasibilityAssessment{}, fmt.Errorf("%w: deployment mode must be %q", ErrInvalidSystemdEvidence, DeploymentSystemdService)
	}
	if !discovery.DiscoveryOnly || discovery.ActivationAuthorized {
		return FeasibilityAssessment{}, fmt.Errorf("%w: input must be a non-authorizing discovery report", ErrInvalidSystemdEvidence)
	}

	requirements := []systemdRequirement{
		{name: "cgroup-v2", evidence: discovery.CgroupV2},
		{name: "cgroup-path", evidence: discovery.CgroupPath},
		{name: "controller-cpu", evidence: discovery.Controllers["cpu"]},
		{name: "controller-memory", evidence: discovery.Controllers["memory"]},
		{name: "controller-pids", evidence: discovery.Controllers["pids"]},
		{name: "controller-io", evidence: discovery.Controllers["io"]},
		{name: "cgroup-kill", evidence: discovery.CgroupKill},
		{name: "systemd-unit-identity", evidence: evidence.UnitIdentity},
		{name: "systemd-delegate", evidence: evidence.DelegateEnabled},
		{name: "delegated-controller-ownership", evidence: evidence.DelegatedControllers},
		{name: "host-owned-outer-boundary", evidence: evidence.OuterBoundaryOwnership},
		{name: "bootstrap-owned-inner-boundary", evidence: evidence.InnerBoundaryDelegation},
		{name: "pre-execution-placement", evidence: evidence.PreExecutionPlacement},
		{name: "manager-owner-death-cleanup", evidence: evidence.OwnerDeathCleanup},
		{name: "payload-control-isolation", evidence: evidence.PayloadControlIsolation},
		{name: "resource-and-authority-policy", evidence: evidence.ResourceAndAuthorityPolicy},
	}

	assessment := FeasibilityAssessment{
		ProfileID:              SystemdDelegatedProfileV1,
		State:                  FeasibilityReady,
		BlockingRequirements:   make([]string, 0),
		UnverifiedRequirements: make([]string, 0),
		ActivationAuthorized:   false,
	}

	for _, requirement := range requirements {
		switch requirement.evidence.State {
		case EvidenceAvailable:
			continue
		case EvidenceUnavailable:
			assessment.BlockingRequirements = append(assessment.BlockingRequirements, requirement.name)
		case EvidenceUnknown, "":
			assessment.UnverifiedRequirements = append(assessment.UnverifiedRequirements, requirement.name)
		default:
			return FeasibilityAssessment{}, fmt.Errorf("%w: requirement %q has unknown evidence state %q", ErrInvalidSystemdEvidence, requirement.name, requirement.evidence.State)
		}
	}

	switch {
	case len(assessment.BlockingRequirements) > 0:
		assessment.State = FeasibilityBlocked
	case len(assessment.UnverifiedRequirements) > 0:
		assessment.State = FeasibilityInsufficient
	}
	return assessment, nil
}
