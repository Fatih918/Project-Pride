//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

var ErrInvalidCgroupV2Inspection = errors.New("invalid cgroup v2 layout inspection")

// CgroupNodeObservation contains read-only observations from one live cgroup.
// It is diagnostic evidence, not proof of exclusive ownership or authority.
type CgroupNodeObservation struct {
	Path           string
	Directory      Evidence
	Type           Evidence
	Processes      Evidence
	ProcessIDs     []uint32
	Populated      Evidence
	SubtreeControl Evidence
}

// CgroupV2LayoutInspection reports a point-in-time, read-only view of the
// configured cgroup topology. It never authorizes runtime activation.
type CgroupV2LayoutInspection struct {
	Nodes                    map[string]CgroupNodeObservation
	InternalProcessPlacement Evidence
	ControllerPropagation    Evidence
	ReadOnly                 bool
	ActivationAuthorized     bool
}

// InspectCgroupV2Layout reads the live cgroupfs nodes described by layout.
// The paths must be paths in the supplied filesystem namespace (normally the
// resolved cgroup2 mount). This function performs no writes and cannot prove
// stable ownership, effective write authority, or race-free process placement.
func InspectCgroupV2Layout(
	ctx context.Context,
	filesystem fs.FS,
	layout CgroupV2Layout,
) (CgroupV2LayoutInspection, error) {
	if ctx == nil || filesystem == nil {
		return CgroupV2LayoutInspection{}, errors.New("cgroup layout inspection requires context and filesystem")
	}
	if err := ValidateCgroupV2Layout(layout); err != nil {
		return CgroupV2LayoutInspection{}, fmt.Errorf("%w: %v", ErrInvalidCgroupV2Inspection, err)
	}
	result := CgroupV2LayoutInspection{
		Nodes:                make(map[string]CgroupNodeObservation, 6),
		ReadOnly:             true,
		ActivationAuthorized: false,
	}
	nodes := map[string]string{
		"service-root":       layout.ServiceRoot,
		"host-control":       layout.HostControl,
		"runtime-root":       layout.RuntimeRoot,
		"bootstrap":          layout.Bootstrap,
		"payload-delegation": layout.PayloadDelegation,
		"payload":            layout.Payload,
	}
	for name, nodePath := range nodes {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		result.Nodes[name] = inspectCgroupNode(filesystem, nodePath)
	}

	internal := []string{"service-root", "runtime-root", "payload-delegation"}
	placementState := EvidenceAvailable
	placementDetail := "service root, runtime root, and payload-delegation boundary report no direct processes in this read-only snapshot"
	for _, name := range internal {
		observation := result.Nodes[name]
		switch observation.Processes.State {
		case EvidenceAvailable:
			if observation.Processes.Detail != "0" {
				placementState = EvidenceUnavailable
				placementDetail = name + " contains direct processes in the observed snapshot"
			}
		case EvidenceUnavailable:
			placementState = EvidenceUnavailable
			placementDetail = name + " does not expose a readable cgroup process list"
		case EvidenceUnknown:
			if placementState != EvidenceUnavailable {
				placementState = EvidenceUnknown
				placementDetail = name + " process membership is unknown"
			}
		default:
			placementState = EvidenceUnknown
			placementDetail = name + " process membership has an invalid evidence state"
		}
	}
	result.InternalProcessPlacement = Evidence{
		State:  placementState,
		Detail: placementDetail + "; this non-atomic snapshot is not a placement proof",
	}

	controllerNodes := []string{"service-root", "runtime-root", "payload-delegation"}
	controllerState := EvidenceAvailable
	controllerDetails := make([]string, 0, len(controllerNodes))
	for _, name := range controllerNodes {
		observation := result.Nodes[name]
		if observation.SubtreeControl.State == EvidenceUnavailable {
			controllerState = EvidenceUnavailable
		} else if observation.SubtreeControl.State != EvidenceAvailable && controllerState != EvidenceUnavailable {
			controllerState = EvidenceUnknown
		}
		controllerDetails = append(controllerDetails, name+"="+observation.SubtreeControl.Detail)
	}
	result.ControllerPropagation = Evidence{
		State:  controllerState,
		Detail: strings.Join(controllerDetails, "; "),
	}
	return result, nil
}

func inspectCgroupNode(filesystem fs.FS, nodePath string) CgroupNodeObservation {
	observation := CgroupNodeObservation{Path: nodePath}
	root := strings.TrimPrefix(path.Clean(nodePath), "/")
	info, err := fs.Stat(filesystem, root)
	if err != nil {
		state := EvidenceUnknown
		if errors.Is(err, fs.ErrNotExist) {
			state = EvidenceUnavailable
		}
		observation.Directory = Evidence{State: state, Detail: "cannot inspect cgroup directory: " + err.Error()}
		observation.Type = Evidence{State: EvidenceUnknown, Detail: "cgroup directory is not verified"}
		observation.Processes = Evidence{State: EvidenceUnknown, Detail: "cgroup directory is not verified"}
		observation.Populated = Evidence{State: EvidenceUnknown, Detail: "cgroup directory is not verified"}
		observation.SubtreeControl = Evidence{State: EvidenceUnknown, Detail: "cgroup directory is not verified"}
		return observation
	}
	if !info.IsDir() {
		observation.Directory = Evidence{State: EvidenceUnavailable, Detail: "path is not a directory"}
		observation.Type = Evidence{State: EvidenceUnknown, Detail: "cgroup path is not a directory"}
		observation.Processes = Evidence{State: EvidenceUnknown, Detail: "cgroup path is not a directory"}
		observation.Populated = Evidence{State: EvidenceUnknown, Detail: "cgroup path is not a directory"}
		observation.SubtreeControl = Evidence{State: EvidenceUnknown, Detail: "cgroup path is not a directory"}
		return observation
	}
	observation.Directory = Evidence{State: EvidenceAvailable, Detail: "cgroup directory exists"}

	typeValue, typeErr := readTrimmed(filesystem, path.Join(root, "cgroup.type"))
	if typeErr != nil {
		observation.Type = Evidence{State: EvidenceUnknown, Detail: "cannot read cgroup.type: " + typeErr.Error()}
	} else if typeValue == "domain" {
		observation.Type = Evidence{State: EvidenceAvailable, Detail: typeValue}
	} else {
		observation.Type = Evidence{State: EvidenceUnavailable, Detail: "expected domain cgroup, found " + typeValue}
	}

	processData, processErr := fs.ReadFile(filesystem, path.Join(root, "cgroup.procs"))
	if processErr != nil {
		observation.Processes = Evidence{State: EvidenceUnknown, Detail: "cannot read cgroup.procs: " + processErr.Error()}
	} else {
		processIDs, parseErr := parseCgroupProcesses(string(processData))
		if parseErr != nil {
			observation.Processes = Evidence{State: EvidenceUnknown, Detail: parseErr.Error()}
		} else {
			observation.ProcessIDs = processIDs
			observation.Processes = Evidence{State: EvidenceAvailable, Detail: strconv.Itoa(len(processIDs))}
		}
	}

	events, eventsErr := fs.ReadFile(filesystem, path.Join(root, "cgroup.events"))
	if eventsErr != nil {
		observation.Populated = Evidence{State: EvidenceUnknown, Detail: "cannot read cgroup.events: " + eventsErr.Error()}
	} else {
		populated, parseErr := parseCgroupPopulated(string(events))
		if parseErr != nil {
			observation.Populated = Evidence{State: EvidenceUnknown, Detail: parseErr.Error()}
		} else {
			observation.Populated = Evidence{State: EvidenceAvailable, Detail: strconv.Itoa(populated)}
		}
	}

	controllers, controllerErr := readTrimmed(filesystem, path.Join(root, "cgroup.subtree_control"))
	if controllerErr != nil {
		observation.SubtreeControl = Evidence{State: EvidenceUnknown, Detail: "cannot read cgroup.subtree_control: " + controllerErr.Error()}
	} else {
		enabled := make(map[string]struct{})
		for _, controller := range strings.Fields(controllers) {
			controller = strings.TrimPrefix(controller, "+")
			if controller != "" && !strings.HasPrefix(controller, "-") {
				enabled[controller] = struct{}{}
			}
		}
		missing := make([]string, 0)
		for _, required := range requiredControllers {
			if _, ok := enabled[required]; !ok {
				missing = append(missing, required)
			}
		}
		if len(missing) == 0 {
			observation.SubtreeControl = Evidence{State: EvidenceAvailable, Detail: "all required controllers enabled"}
		} else {
			observation.SubtreeControl = Evidence{State: EvidenceUnavailable, Detail: "missing enabled controllers: " + strings.Join(missing, ",")}
		}
	}
	return observation
}

func parseCgroupProcesses(contents string) ([]uint32, error) {
	processIDs := make([]uint32, 0)
	seen := make(map[uint32]struct{})
	for _, line := range strings.Fields(contents) {
		pid, err := strconv.ParseUint(line, 10, 32)
		if err != nil || pid == 0 {
			return nil, errors.New("cgroup.procs contains an invalid process ID")
		}
		processID := uint32(pid)
		if _, exists := seen[processID]; exists {
			return nil, errors.New("cgroup.procs contains a duplicate process ID")
		}
		seen[processID] = struct{}{}
		processIDs = append(processIDs, processID)
	}
	return processIDs, nil
}

func countCgroupProcesses(contents string) (int, error) {
	processIDs, err := parseCgroupProcesses(contents)
	if err != nil {
		return 0, err
	}
	return len(processIDs), nil
}

func parseCgroupPopulated(contents string) (int, error) {
	found := false
	populated := 0
	for _, line := range strings.Split(strings.TrimSpace(contents), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "populated" {
			if found || (fields[1] != "0" && fields[1] != "1") {
				return 0, errors.New("cgroup.events contains an invalid populated value")
			}
			found = true
			if fields[1] == "1" {
				populated = 1
			}
		}
	}
	if !found {
		return 0, errors.New("cgroup.events does not contain populated")
	}
	return populated, nil
}
