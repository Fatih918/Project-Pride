//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

var ErrSystemdControllerEnablement = errors.New("systemd delegated controller enablement failed")

// SystemdControllerEnablement records kernel-read-back evidence that the
// delegated service root exposes every required controller to child cgroups.
// It is a startup prerequisite, never runtime activation authorization.
type SystemdControllerEnablement struct {
	UnitName             string
	ServiceRoot          string
	HostControl          string
	HostPID              int
	EnabledControllers   []string
	Changed              bool
	Verified             bool
	ActivationAuthorized bool
}

type systemdControllerEnablementBackend interface {
	Enable(serviceRoot, hostControl string, hostPID int) ([]string, bool, error)
}

// EnableSystemdDelegatedControllers enables the required controllers for
// descendants of the delegated systemd service root. It must run only after
// PrepareSystemdHostControl and PlaceCurrentHostInSystemdControl have
// succeeded. The service root must contain no direct processes.
func EnableSystemdDelegatedControllers(ctx context.Context, reader SystemdUnitReader, unitName string) (SystemdControllerEnablement, error) {
	return enableSystemdDelegatedControllers(ctx, reader, unitName, os.Getpid(), os.ReadFile, osSystemdControllerEnablementBackend{})
}

type systemdControllerReadFile func(string) ([]byte, error)

func enableSystemdDelegatedControllers(
	ctx context.Context,
	reader SystemdUnitReader,
	unitName string,
	hostPID int,
	readFile systemdControllerReadFile,
	backend systemdControllerEnablementBackend,
) (SystemdControllerEnablement, error) {
	if ctx == nil || reader == nil || readFile == nil || backend == nil ||
		hostPID <= 0 || !validSystemdServiceName(unitName) {
		return SystemdControllerEnablement{}, ErrSystemdControllerEnablement
	}
	if err := ctx.Err(); err != nil {
		return SystemdControllerEnablement{}, err
	}
	unit, err := reader.ReadUnit(ctx, unitName)
	if err != nil {
		return SystemdControllerEnablement{}, fmt.Errorf("%w: read live systemd unit: %v", ErrSystemdControllerEnablement, err)
	}
	if unit.Name != unitName || unit.ActiveState != "active" || !unit.Delegate ||
		!validAbsoluteCleanPath(unit.ControlGroup) {
		return SystemdControllerEnablement{}, fmt.Errorf("%w: exact active delegated unit is not verified", ErrSystemdControllerEnablement)
	}
	delegated := make(map[string]struct{}, len(unit.DelegateControllers))
	for _, controller := range unit.DelegateControllers {
		if !validControllerName(controller) {
			return SystemdControllerEnablement{}, fmt.Errorf("%w: invalid delegated controller list", ErrSystemdControllerEnablement)
		}
		if _, exists := delegated[controller]; exists {
			return SystemdControllerEnablement{}, fmt.Errorf("%w: duplicate delegated controller", ErrSystemdControllerEnablement)
		}
		delegated[controller] = struct{}{}
	}
	for _, controller := range requiredControllers {
		if _, ok := delegated[controller]; !ok {
			return SystemdControllerEnablement{}, fmt.Errorf("%w: systemd has not delegated controller %s", ErrSystemdControllerEnablement, controller)
		}
	}
	if err := ctx.Err(); err != nil {
		return SystemdControllerEnablement{}, err
	}

	mountInfo, err := readFile("/proc/self/mountinfo")
	if err != nil {
		return SystemdControllerEnablement{}, fmt.Errorf("%w: read cgroup mount information: %v", ErrSystemdControllerEnablement, err)
	}
	mount, found, err := findCgroup2Mount(string(mountInfo))
	if err != nil || !found {
		return SystemdControllerEnablement{}, fmt.Errorf("%w: resolve cgroup v2 mount: %v", ErrSystemdControllerEnablement, err)
	}
	membership, err := readFile("/proc/self/cgroup")
	if err != nil {
		return SystemdControllerEnablement{}, fmt.Errorf("%w: read current Host cgroup membership: %v", ErrSystemdControllerEnablement, err)
	}
	hostPath, err := unifiedCgroupPath(string(membership))
	if err != nil || hostPath != path.Join(unit.ControlGroup, "host-control") {
		return SystemdControllerEnablement{}, fmt.Errorf("%w: current Host must already be inside the exact host-control child", ErrSystemdControllerEnablement)
	}
	serviceRoot, err := resolveCgroupDirectory(mount, unit.ControlGroup)
	if err != nil {
		return SystemdControllerEnablement{}, fmt.Errorf("%w: resolve service cgroup: %v", ErrSystemdControllerEnablement, err)
	}
	hostControl, err := resolveCgroupDirectory(mount, path.Join(unit.ControlGroup, "host-control"))
	if err != nil {
		return SystemdControllerEnablement{}, fmt.Errorf("%w: resolve Host-control cgroup: %v", ErrSystemdControllerEnablement, err)
	}
	if err := ctx.Err(); err != nil {
		return SystemdControllerEnablement{}, err
	}
	enabled, changed, err := backend.Enable(serviceRoot, hostControl, hostPID)
	if err != nil {
		return SystemdControllerEnablement{}, fmt.Errorf("%w: %v", ErrSystemdControllerEnablement, err)
	}
	if !sameControllerSet(enabled, requiredControllers) {
		return SystemdControllerEnablement{}, fmt.Errorf("%w: backend did not verify the complete required controller set", ErrSystemdControllerEnablement)
	}
	after, err := reader.ReadUnit(ctx, unitName)
	if err != nil || after.Name != unit.Name || after.ControlGroup != unit.ControlGroup ||
		after.ActiveState != "active" || !after.Delegate ||
		!sameControllerSet(after.DelegateControllers, unit.DelegateControllers) {
		return SystemdControllerEnablement{}, fmt.Errorf("%w: systemd unit identity changed during controller enablement", ErrSystemdControllerEnablement)
	}
	if err := ctx.Err(); err != nil {
		return SystemdControllerEnablement{}, err
	}
	return SystemdControllerEnablement{
		UnitName: unitName, ServiceRoot: serviceRoot, HostControl: hostControl,
		HostPID: hostPID, EnabledControllers: append([]string(nil), enabled...),
		Changed: changed, Verified: true, ActivationAuthorized: false,
	}, nil
}

type osSystemdControllerEnablementBackend struct{}

func (osSystemdControllerEnablementBackend) Enable(serviceRoot, hostControl string, hostPID int) ([]string, bool, error) {
	serviceFD, err := openDirectoryNoFollow(serviceRoot)
	if err != nil {
		return nil, false, fmt.Errorf("open service cgroup without following symlinks: %w", err)
	}
	defer unix.Close(serviceFD)
	hostFD, err := openDirectoryNoFollow(hostControl)
	if err != nil {
		return nil, false, fmt.Errorf("open host-control without following symlinks: %w", err)
	}
	defer unix.Close(hostFD)
	for _, fd := range []int{serviceFD, hostFD} {
		var stat unix.Statfs_t
		if err := unix.Fstatfs(fd, &stat); err != nil || uint64(stat.Type) != uint64(unix.CGROUP2_SUPER_MAGIC) {
			return nil, false, errors.New("service and host-control must be on cgroup v2")
		}
	}
	serviceType, err := readCgroupFile(serviceFD, "cgroup.type")
	if err != nil || serviceType != "domain" {
		return nil, false, errors.New("service root must be a domain cgroup")
	}
	hostType, err := readCgroupFile(hostFD, "cgroup.type")
	if err != nil || hostType != "domain" {
		return nil, false, errors.New("host-control must be a domain cgroup")
	}
	servicePIDs, err := readCgroupPIDs(serviceFD)
	if err != nil || len(servicePIDs) != 0 {
		return nil, false, errors.New("service root must contain no direct processes before enabling domain controllers")
	}
	hostPIDs, err := readCgroupPIDs(hostFD)
	if err != nil || !containsPID(hostPIDs, hostPID) {
		return nil, false, errors.New("current Host PID must remain inside host-control")
	}

	availableText, err := readCgroupFile(serviceFD, "cgroup.controllers")
	if err != nil {
		return nil, false, fmt.Errorf("read available controllers: %w", err)
	}
	available, err := parseControllerSet(availableText, false)
	if err != nil {
		return nil, false, fmt.Errorf("parse available controllers: %w", err)
	}
	for _, controller := range requiredControllers {
		if _, ok := available[controller]; !ok {
			return nil, false, fmt.Errorf("required controller %s is not available at service root", controller)
		}
	}

	enabledText, err := readCgroupFile(serviceFD, "cgroup.subtree_control")
	if err != nil {
		return nil, false, fmt.Errorf("read enabled subtree controllers: %w", err)
	}
	enabled, err := parseControllerSet(enabledText, true)
	if err != nil {
		return nil, false, fmt.Errorf("parse enabled subtree controllers: %w", err)
	}
	missing := make([]string, 0, len(requiredControllers))
	for _, controller := range requiredControllers {
		if _, ok := enabled[controller]; !ok {
			missing = append(missing, controller)
		}
	}
	changed := len(missing) > 0
	if changed {
		// cgroup v2 requires the parent to have no internal processes when
		// domain controllers are enabled. Recheck immediately before mutation.
		servicePIDs, err = readCgroupPIDs(serviceFD)
		if err != nil || len(servicePIDs) != 0 {
			return nil, false, errors.New("service root gained a direct process before controller mutation")
		}
		var commands []string
		for _, controller := range requiredControllers {
			if _, ok := enabled[controller]; !ok {
				commands = append(commands, "+"+controller)
			}
		}
		fileFD, err := unix.Openat(serviceFD, "cgroup.subtree_control", unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			return nil, false, fmt.Errorf("open cgroup.subtree_control: %w", err)
		}
		payload := strings.Join(commands, " ")
		n, writeErr := unix.Write(fileFD, []byte(payload))
		closeErr := unix.Close(fileFD)
		if writeErr != nil || n != len(payload) || closeErr != nil {
			return nil, false, errors.Join(writeErr, closeErr, errors.New("incomplete subtree controller update"))
		}
	}

	// Never trust the write result: read back kernel state and membership.
	enabledText, err = readCgroupFile(serviceFD, "cgroup.subtree_control")
	if err != nil {
		return nil, changed, fmt.Errorf("read back subtree controllers: %w", err)
	}
	enabled, err = parseControllerSet(enabledText, true)
	if err != nil {
		return nil, changed, fmt.Errorf("parse read-back subtree controllers: %w", err)
	}
	for _, controller := range requiredControllers {
		if _, ok := enabled[controller]; !ok {
			return nil, changed, fmt.Errorf("controller %s was not enabled by the kernel", controller)
		}
	}
	servicePIDs, err = readCgroupPIDs(serviceFD)
	if err != nil || len(servicePIDs) != 0 {
		return nil, changed, errors.New("service root is not empty after controller enablement")
	}
	hostPIDs, err = readCgroupPIDs(hostFD)
	if err != nil || !containsPID(hostPIDs, hostPID) {
		return nil, changed, errors.New("Host PID left host-control during controller enablement")
	}
	return append([]string(nil), requiredControllers...), changed, nil
}

func parseControllerSet(contents string, allowKernelPrefix bool) (map[string]struct{}, error) {
	result := make(map[string]struct{})
	for _, token := range strings.Fields(contents) {
		name := token
		if allowKernelPrefix && strings.HasPrefix(name, "+") {
			name = strings.TrimPrefix(name, "+")
		}
		if !validControllerName(name) {
			return nil, errors.New("controller list contains an invalid name")
		}
		if _, exists := result[name]; exists {
			return nil, errors.New("controller list contains a duplicate name")
		}
		result[name] = struct{}{}
	}
	return result, nil
}

func validControllerName(name string) bool {
	if name == "" {
		return false
	}
	for _, char := range name {
		if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '_' {
			return false
		}
	}
	return true
}

// Keep strconv linked here to make the PID type boundary explicit in tests and
// to avoid accepting a zero or non-decimal Host PID in future adapters.
var _ = strconv.IntSize
