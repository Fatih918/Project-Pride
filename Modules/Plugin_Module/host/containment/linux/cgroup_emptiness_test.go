//go:build linux

package linux

import (
	"testing"
)

func TestEvaluateCgroupV2EmptinessRequiresRecursiveEmptyState(t *testing.T) {
	inspection := CgroupV2LayoutInspection{
		Nodes: map[string]CgroupNodeObservation{
			"runtime-root": {
				Processes: Evidence{State: EvidenceAvailable, Detail: "0"},
				Populated: Evidence{State: EvidenceAvailable, Detail: "0"},
			},
			"payload": {
				Processes: Evidence{State: EvidenceAvailable, Detail: "0"},
				Populated: Evidence{State: EvidenceAvailable, Detail: "0"},
			},
		},
		ReadOnly: true,
	}
	result, err := EvaluateCgroupV2Emptiness(inspection)
	if err != nil {
		t.Fatal(err)
	}
	if result.RuntimeBoundary.State != EvidenceAvailable || result.PayloadBoundary.State != EvidenceAvailable {
		t.Fatalf("emptiness = %+v, want both boundaries empty", result)
	}
	if !result.ReadOnly || result.ActivationAuthorized {
		t.Fatalf("result must remain read-only and non-authorizing: %+v", result)
	}
}

func TestEvaluateCgroupV2EmptinessDetectsDescendantProcesses(t *testing.T) {
	inspection := CgroupV2LayoutInspection{
		Nodes: map[string]CgroupNodeObservation{
			"runtime-root": {
				Processes: Evidence{State: EvidenceAvailable, Detail: "0"},
				Populated: Evidence{State: EvidenceAvailable, Detail: "1"},
			},
			"payload": {
				Processes: Evidence{State: EvidenceAvailable, Detail: "0"},
				Populated: Evidence{State: EvidenceAvailable, Detail: "1"},
			},
		},
		ReadOnly: true,
	}
	result, err := EvaluateCgroupV2Emptiness(inspection)
	if err != nil {
		t.Fatal(err)
	}
	if result.RuntimeBoundary.State != EvidenceUnavailable || result.PayloadBoundary.State != EvidenceUnavailable {
		t.Fatalf("emptiness = %+v, want populated subtrees reported unavailable", result)
	}
}

func TestEvaluateCgroupV2EmptinessPreservesUnknownAndMissingEvidence(t *testing.T) {
	inspection := CgroupV2LayoutInspection{
		Nodes: map[string]CgroupNodeObservation{
			"runtime-root": {
				Populated: Evidence{State: EvidenceUnknown, Detail: "cannot read cgroup.events"},
			},
		},
		ReadOnly: true,
	}
	result, err := EvaluateCgroupV2Emptiness(inspection)
	if err != nil {
		t.Fatal(err)
	}
	if result.RuntimeBoundary.State != EvidenceUnknown || result.PayloadBoundary.State != EvidenceUnknown {
		t.Fatalf("emptiness = %+v, want unknown for unreadable and missing nodes", result)
	}
}

func TestEvaluateCgroupV2EmptinessRejectsContradictorySnapshot(t *testing.T) {
	inspection := CgroupV2LayoutInspection{
		Nodes: map[string]CgroupNodeObservation{
			"runtime-root": {
				Processes:  Evidence{State: EvidenceAvailable, Detail: "1"},
				ProcessIDs: []uint32{42},
				Populated:  Evidence{State: EvidenceAvailable, Detail: "0"},
			},
			"payload": {
				Populated: Evidence{State: EvidenceAvailable, Detail: "0"},
			},
		},
		ReadOnly: true,
	}
	result, err := EvaluateCgroupV2Emptiness(inspection)
	if err != nil {
		t.Fatal(err)
	}
	if result.RuntimeBoundary.State != EvidenceUnknown {
		t.Fatalf("runtime emptiness = %+v, want unknown for contradictory observations", result.RuntimeBoundary)
	}
}

func TestEvaluateCgroupV2EmptinessRejectsAuthorizingOrInvalidInput(t *testing.T) {
	tests := []struct {
		name       string
		inspection CgroupV2LayoutInspection
	}{
		{name: "missing nodes"},
		{name: "not read only", inspection: CgroupV2LayoutInspection{Nodes: map[string]CgroupNodeObservation{}, ReadOnly: false}},
		{name: "authorizing", inspection: CgroupV2LayoutInspection{Nodes: map[string]CgroupNodeObservation{}, ReadOnly: true, ActivationAuthorized: true}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := EvaluateCgroupV2Emptiness(test.inspection); err == nil {
				t.Fatal("invalid inspection unexpectedly accepted")
			}
		})
	}
}

func TestEvaluateCgroupV2EmptinessRejectsMalformedPopulatedValue(t *testing.T) {
	inspection := CgroupV2LayoutInspection{
		Nodes: map[string]CgroupNodeObservation{
			"runtime-root": {Populated: Evidence{State: EvidenceAvailable, Detail: "2"}},
			"payload":      {Populated: Evidence{State: EvidenceAvailable, Detail: "0"}},
		},
		ReadOnly: true,
	}
	result, err := EvaluateCgroupV2Emptiness(inspection)
	if err != nil {
		t.Fatal(err)
	}
	if result.RuntimeBoundary.State != EvidenceUnknown {
		t.Fatalf("runtime emptiness = %+v, want unknown for malformed populated value", result.RuntimeBoundary)
	}
}
