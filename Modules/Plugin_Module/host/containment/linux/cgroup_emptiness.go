//go:build linux

package linux

import (
	"errors"
	"fmt"
	"strconv"
)

// CgroupV2EmptinessInspection reports whether the Host-owned outer runtime
// boundary and Bootstrap-owned payload boundary were empty in one prior
// read-only cgroup.events snapshot. It is diagnostic evidence only.
type CgroupV2EmptinessInspection struct {
	RuntimeBoundary       Evidence
	PayloadBoundary       Evidence
	ReadOnly              bool
	ActivationAuthorized  bool
}

// EvaluateCgroupV2Emptiness derives recursive subtree-emptiness evidence from
// an InspectCgroupV2Layout result. cgroup.events populated=0 is the kernel
// signal that the cgroup and its descendants contain no processes; an empty
// cgroup.procs alone is insufficient because descendants may still exist.
//
// The input snapshot is point-in-time and non-atomic across cgroup files.
// Callers must take a fresh snapshot after a cleanup operation. This function
// performs no writes, waits, termination, migration, or activation.
func EvaluateCgroupV2Emptiness(
	inspection CgroupV2LayoutInspection,
) (CgroupV2EmptinessInspection, error) {
	if inspection.Nodes == nil || !inspection.ReadOnly || inspection.ActivationAuthorized {
		return CgroupV2EmptinessInspection{}, errors.New("cgroup emptiness evaluation requires a non-authorizing read-only layout inspection")
	}

	result := CgroupV2EmptinessInspection{
		RuntimeBoundary:      evaluateCgroupNodeEmptiness(inspection.Nodes, "runtime-root"),
		PayloadBoundary:      evaluateCgroupNodeEmptiness(inspection.Nodes, "payload"),
		ReadOnly:             true,
		ActivationAuthorized: false,
	}
	return result, nil
}

func evaluateCgroupNodeEmptiness(
	nodes map[string]CgroupNodeObservation,
	name string,
) Evidence {
	node, ok := nodes[name]
	if !ok {
		return Evidence{State: EvidenceUnknown, Detail: name + " cgroup observation is missing"}
	}
	if node.Populated.State != EvidenceAvailable {
		state := node.Populated.State
		if state == "" {
			state = EvidenceUnknown
		}
		return Evidence{
			State:  state,
			Detail: name + " recursive populated state is not available: " + node.Populated.Detail,
		}
	}

	populated, err := strconv.Atoi(node.Populated.Detail)
	if err != nil || (populated != 0 && populated != 1) {
		return Evidence{
			State:  EvidenceUnknown,
			Detail: name + " has an invalid populated observation",
		}
	}
	if populated == 1 {
		return Evidence{
			State:  EvidenceUnavailable,
			Detail: name + " or one of its descendants still contains processes",
		}
	}
	if node.Processes.State == EvidenceAvailable && len(node.ProcessIDs) > 0 {
		return Evidence{
			State:  EvidenceUnknown,
			Detail: fmt.Sprintf("%s reports populated=0 but lists %d direct processes; observations are inconsistent", name, len(node.ProcessIDs)),
		}
	}
	return Evidence{
		State:  EvidenceAvailable,
		Detail: name + " and its descendants reported populated=0",
	}
}
