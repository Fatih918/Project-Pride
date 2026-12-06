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

var ErrSystemdProvisioningPreflight = errors.New("systemd cgroup provisioning preflight failed")

// SystemdProvisioningRoot is a read-only result. It identifies the verified
// service subtree and the Host control child; it is not an authorization token.
type SystemdProvisioningRoot struct {
	UnitName       string
	ServiceRoot    string
	HostControl    string
	Required       []string
	PreflightOnly  bool
	ActivationAuthorized bool
}

// InspectSystemdProvisioningRoot verifies the prerequisites for a future
// mutating systemd cgroup manager. filesystem is rooted at the trusted cgroup2
// mount, and unit must come from a live SystemdUnitReader. No files are changed.
func InspectSystemdProvisioningRoot(
	ctx context.Context,
	filesystem fs.FS,
	unit SystemdUnitSnapshot,
	hostPID int,
) (SystemdProvisioningRoot, error) {
	if ctx == nil || filesystem == nil || hostPID <= 0 ||
		!validSystemdServiceName(unit.Name) || unit.ActiveState != "active" ||
		!unit.Delegate || !validAbsoluteCleanPath(unit.ControlGroup) {
		return SystemdProvisioningRoot{}, ErrSystemdProvisioningPreflight
	}
	if err := ctx.Err(); err != nil {
		return SystemdProvisioningRoot{}, err
	}
	delegated := make(map[string]struct{}, len(unit.DelegateControllers))
	for _, controller := range unit.DelegateControllers {
		if controller == "" {
			return SystemdProvisioningRoot{}, ErrSystemdProvisioningPreflight
		}
		if _, exists := delegated[controller]; exists {
			return SystemdProvisioningRoot{}, ErrSystemdProvisioningPreflight
		}
		delegated[controller] = struct{}{}
	}
	for _, controller := range requiredControllers {
		if _, ok := delegated[controller]; !ok {
			return SystemdProvisioningRoot{}, fmt.Errorf("%w: systemd has not delegated controller %s", ErrSystemdProvisioningPreflight, controller)
		}
	}

	serviceRoot := strings.TrimPrefix(unit.ControlGroup, "/")
	if serviceRoot == "" || path.Clean(serviceRoot) != serviceRoot || strings.HasPrefix(serviceRoot, "../") {
		return SystemdProvisioningRoot{}, ErrSystemdProvisioningPreflight
	}
	hostControl := path.Join(serviceRoot, "host-control")

	serviceType, err := readTrimmed(filesystem, path.Join(serviceRoot, "cgroup.type"))
	if err != nil || serviceType != "domain" {
		return SystemdProvisioningRoot{}, fmt.Errorf("%w: service root must be a readable domain cgroup", ErrSystemdProvisioningPreflight)
	}
	serviceProcesses, err := fs.ReadFile(filesystem, path.Join(serviceRoot, "cgroup.procs"))
	if err != nil {
		return SystemdProvisioningRoot{}, fmt.Errorf("%w: cannot inspect service-root process membership: %v", ErrSystemdProvisioningPreflight, err)
	}
	count, err := countCgroupProcesses(string(serviceProcesses))
	if err != nil || count != 0 {
		return SystemdProvisioningRoot{}, fmt.Errorf("%w: service root must contain no direct processes before enabling controllers", ErrSystemdProvisioningPreflight)
	}
	enabledText, err := readTrimmed(filesystem, path.Join(serviceRoot, "cgroup.subtree_control"))
	if err != nil {
		return SystemdProvisioningRoot{}, fmt.Errorf("%w: cannot inspect service-root subtree controllers: %v", ErrSystemdProvisioningPreflight, err)
	}
	enabled := make(map[string]struct{})
	for _, controller := range strings.Fields(enabledText) {
		enabled[strings.TrimPrefix(controller, "+")] = struct{}{}
	}
	for _, controller := range requiredControllers {
		if _, ok := enabled[controller]; !ok {
			return SystemdProvisioningRoot{}, fmt.Errorf("%w: service root has not enabled controller %s", ErrSystemdProvisioningPreflight, controller)
		}
	}

	hostControlType, err := readTrimmed(filesystem, path.Join(hostControl, "cgroup.type"))
	if err != nil || hostControlType != "domain" {
		return SystemdProvisioningRoot{}, fmt.Errorf("%w: Host control child must exist as a domain cgroup", ErrSystemdProvisioningPreflight)
	}
	hostProcesses, err := fs.ReadFile(filesystem, path.Join(hostControl, "cgroup.procs"))
	if err != nil {
		return SystemdProvisioningRoot{}, fmt.Errorf("%w: cannot inspect Host control membership: %v", ErrSystemdProvisioningPreflight, err)
	}
	pids, err := parseCgroupProcesses(string(hostProcesses))
	if err != nil {
		return SystemdProvisioningRoot{}, fmt.Errorf("%w: invalid Host control membership: %v", ErrSystemdProvisioningPreflight, err)
	}
	hostFound := false
	for _, pid := range pids {
		if uint64(pid) == uint64(hostPID) {
			hostFound = true
			break
		}
	}
	if !hostFound {
		return SystemdProvisioningRoot{}, fmt.Errorf("%w: current Host process is not inside host-control", ErrSystemdProvisioningPreflight)
	}
	if err := ctx.Err(); err != nil {
		return SystemdProvisioningRoot{}, err
	}

	return SystemdProvisioningRoot{
		UnitName: unit.Name, ServiceRoot: serviceRoot, HostControl: hostControl,
		Required: append([]string(nil), requiredControllers...),
		PreflightOnly: true, ActivationAuthorized: false,
	}, nil
}

func parseSingleCgroupPID(contents string) (int, error) {
	fields := strings.Fields(contents)
	if len(fields) != 1 {
		return 0, ErrSystemdProvisioningPreflight
	}
	value, err := strconv.Atoi(fields[0])
	if err != nil || value <= 0 {
		return 0, ErrSystemdProvisioningPreflight
	}
	return value, nil
}
