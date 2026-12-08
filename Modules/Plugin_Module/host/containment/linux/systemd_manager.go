//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
)

var ErrInvalidSystemdUnitSnapshot = errors.New("invalid systemd unit snapshot")

// SystemdUnitSnapshot contains properties read back from the systemd manager.
// A production reader must obtain these values from the manager, not from a
// unit file, environment variables, Plugin metadata, or caller configuration.
type SystemdUnitSnapshot struct {
	Name                string
	ControlGroup        string
	ActiveState         string
	MainPID             uint32
	Delegate            bool
	DelegateControllers []string
}

// SystemdUnitReader is the narrow read-only boundary to the systemd manager.
// Its implementation belongs to trusted Host composition. It must query the
// live manager state for the exact requested unit and must not synthesize
// properties from desired configuration.
type SystemdUnitReader interface {
	ReadUnit(ctx context.Context, unitName string) (SystemdUnitSnapshot, error)
}

// CollectSystemdEvidence maps live systemd unit properties into the subset of
// containment evidence that those properties can actually establish.
//
// This function does not connect to D-Bus itself. The supplied reader is a
// trusted Host adapter; a D-Bus implementation and behavioral verification
// remain separate work. Facts not derivable from unit properties deliberately
// remain unknown, so this function cannot make the feasibility profile ready.
func CollectSystemdEvidence(
	ctx context.Context,
	reader SystemdUnitReader,
	unitName string,
	discovery Report,
) (SystemdEvidence, error) {
	if ctx == nil || reader == nil {
		return SystemdEvidence{}, errors.New("systemd evidence collection requires context and reader")
	}
	if discovery.DeploymentMode != DeploymentSystemdService ||
		!discovery.DiscoveryOnly ||
		discovery.ActivationAuthorized {
		return SystemdEvidence{}, fmt.Errorf("%w: expected non-authorizing systemd-service discovery", ErrInvalidSystemdEvidence)
	}
	if !validSystemdServiceName(unitName) {
		return SystemdEvidence{}, fmt.Errorf("%w: unit name must identify a .service unit", ErrInvalidSystemdUnitSnapshot)
	}
	if err := ctx.Err(); err != nil {
		return SystemdEvidence{}, err
	}

	snapshot, err := reader.ReadUnit(ctx, unitName)
	if err != nil {
		return SystemdEvidence{}, fmt.Errorf("read systemd unit %q: %w", unitName, err)
	}
	if err := ctx.Err(); err != nil {
		return SystemdEvidence{}, err
	}
	if snapshot.Name != unitName {
		return SystemdEvidence{}, fmt.Errorf("%w: manager returned unit %q for requested unit %q", ErrInvalidSystemdUnitSnapshot, snapshot.Name, unitName)
	}
	if snapshot.ControlGroup != "" && !validAbsoluteCleanPath(snapshot.ControlGroup) {
		return SystemdEvidence{}, fmt.Errorf("%w: ControlGroup must be empty or a clean absolute cgroup path", ErrInvalidSystemdUnitSnapshot)
	}
	if snapshot.ActiveState == "active" && snapshot.ControlGroup == "" {
		return SystemdEvidence{}, fmt.Errorf("%w: active unit must have a non-empty ControlGroup", ErrInvalidSystemdUnitSnapshot)
	}
	if snapshot.ActiveState == "" {
		return SystemdEvidence{}, fmt.Errorf("%w: ActiveState is empty", ErrInvalidSystemdUnitSnapshot)
	}

	evidence := SystemdEvidence{
		UnitIdentity: Evidence{
			State:  EvidenceUnknown,
			Detail: "systemd unit identity is not fully verified against the discovered Host cgroup",
		},
		OuterBoundaryOwnership: Evidence{
			State:  EvidenceUnknown,
			Detail: "unit properties do not prove Host ownership of runtime cgroup boundaries",
		},
		InnerBoundaryDelegation: Evidence{
			State:  EvidenceUnknown,
			Detail: "unit properties do not prove Bootstrap-only delegation of a nested payload subtree",
		},
		PreExecutionPlacement: Evidence{
			State:  EvidenceUnknown,
			Detail: "unit properties do not prove race-free process placement before execution",
		},
		OwnerDeathCleanup: Evidence{
			State:  EvidenceUnknown,
			Detail: "unit properties alone do not prove cleanup of nested runtime cgroups after Host death",
		},
		PayloadControlIsolation: Evidence{
			State:  EvidenceUnknown,
			Detail: "unit properties do not prove that payload code lacks cgroup control access",
		},
		ResourceAndAuthorityPolicy: Evidence{
			State:  EvidenceUnknown,
			Detail: "resource and authority policy requires separate effective-state readback and behavioral verification",
		},
	}

	if snapshot.ActiveState != "active" {
		evidence.UnitIdentity = Evidence{
			State:  EvidenceUnavailable,
			Detail: "requested systemd unit is not active; ActiveState=" + snapshot.ActiveState,
		}
	} else {
		switch discovery.CgroupPath.State {
		case EvidenceAvailable:
			if cgroupPathBelongsToUnit(discovery.CgroupPath.Detail, snapshot.ControlGroup) {
				evidence.UnitIdentity = Evidence{
					State:  EvidenceAvailable,
					Detail: "systemd manager returned the exact requested active unit and the discovered Host cgroup is within its ControlGroup",
				}
			} else {
				evidence.UnitIdentity = Evidence{
					State:  EvidenceUnavailable,
					Detail: "discovered Host process cgroup is not the systemd unit cgroup or one of its descendants",
				}
			}
		case EvidenceUnavailable:
			evidence.UnitIdentity = Evidence{
				State:  EvidenceUnavailable,
				Detail: "Host process cgroup discovery reports the cgroup path is unavailable",
			}
		default:
			evidence.UnitIdentity = Evidence{
				State:  EvidenceUnknown,
				Detail: "Host process cgroup path is not verified",
			}
		}
	}
	if snapshot.Delegate {
		evidence.DelegateEnabled = Evidence{
			State:  EvidenceAvailable,
			Detail: "systemd manager reports Delegate=true for the active unit",
		}
	} else {
		evidence.DelegateEnabled = Evidence{
			State:  EvidenceUnavailable,
			Detail: "systemd manager reports Delegate=false for the unit",
		}
	}

	available := make(map[string]struct{}, len(snapshot.DelegateControllers))
	for _, controller := range snapshot.DelegateControllers {
		if controller != "" {
			available[controller] = struct{}{}
		}
	}
	missing := make([]string, 0)
	for _, controller := range requiredControllers {
		if _, ok := available[controller]; !ok {
			missing = append(missing, controller)
		}
	}
	if len(missing) == 0 {
		evidence.DelegatedControllers = Evidence{
			State:  EvidenceAvailable,
			Detail: "systemd manager reports all required delegated controllers: " + strings.Join(requiredControllers, ","),
		}
	} else {
		evidence.DelegatedControllers = Evidence{
			State:  EvidenceUnavailable,
			Detail: "systemd manager does not report required delegated controllers: " + strings.Join(missing, ","),
		}
	}

	return evidence, nil
}

func validSystemdServiceName(name string) bool {
	return name != "" && strings.HasSuffix(name, ".service") &&
		!strings.ContainsAny(name, "/\\\\") && name != ".service"
}

func validAbsoluteCleanPath(value string) bool {
	return value != "" && path.IsAbs(value) && path.Clean(value) == value
}

// cgroupPathBelongsToUnit compares the kernel-visible process path reported
// through the cgroup mount with systemd's ControlGroup property. The mount
// prefix may differ, so the systemd path must match the final path components.
func cgroupPathBelongsToUnit(processPath, unitPath string) bool {
	if !validAbsoluteCleanPath(processPath) || !validAbsoluteCleanPath(unitPath) {
		return false
	}
	if processPath == unitPath {
		return true
	}
	marker := strings.TrimSuffix(unitPath, "/") + "/"
	index := strings.LastIndex(processPath, marker)
	return index >= 0 && index+len(marker) < len(processPath)
}
