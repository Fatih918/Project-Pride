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

var ErrSystemdHostControlPreparation = errors.New("systemd Host-control preparation failed")

// SystemdHostControlPreparation records creation/verification of the direct
// host-control child. It is a startup fact, never activation authorization.
type SystemdHostControlPreparation struct {
	UnitName             string
	ServiceRoot          string
	HostControl          string
	HostPID              int
	Created              bool
	Verified             bool
	ActivationAuthorized bool
}

type hostControlPreparationBackend interface {
	Prepare(serviceRoot string, hostPID int) (bool, error)
}

// PrepareSystemdHostControl creates host-control when absent, or verifies the
// existing child. It must run while the current Host is still the only direct
// process in the delegated service root. It does not enable controllers.
func PrepareSystemdHostControl(ctx context.Context, reader SystemdUnitReader, unitName string) (SystemdHostControlPreparation, error) {
	return prepareSystemdHostControl(ctx, reader, unitName, os.Getpid(), os.ReadFile, osHostControlPreparationBackend{})
}

func prepareSystemdHostControl(
	ctx context.Context,
	reader SystemdUnitReader,
	unitName string,
	hostPID int,
	readFile hostControlReadFile,
	backend hostControlPreparationBackend,
) (SystemdHostControlPreparation, error) {
	if ctx == nil || reader == nil || readFile == nil || backend == nil ||
		hostPID <= 0 || !validSystemdServiceName(unitName) {
		return SystemdHostControlPreparation{}, ErrSystemdHostControlPreparation
	}
	if err := ctx.Err(); err != nil {
		return SystemdHostControlPreparation{}, err
	}
	unit, err := reader.ReadUnit(ctx, unitName)
	if err != nil {
		return SystemdHostControlPreparation{}, fmt.Errorf("%w: read live systemd unit: %v", ErrSystemdHostControlPreparation, err)
	}
	if unit.Name != unitName || unit.ActiveState != "active" || !unit.Delegate ||
		!validAbsoluteCleanPath(unit.ControlGroup) {
		return SystemdHostControlPreparation{}, fmt.Errorf("%w: exact active delegated unit is not verified", ErrSystemdHostControlPreparation)
	}
	delegated := make(map[string]struct{}, len(unit.DelegateControllers))
	for _, controller := range unit.DelegateControllers {
		if controller == "" {
			return SystemdHostControlPreparation{}, fmt.Errorf("%w: invalid delegated controller list", ErrSystemdHostControlPreparation)
		}
		if _, exists := delegated[controller]; exists {
			return SystemdHostControlPreparation{}, fmt.Errorf("%w: duplicate delegated controller", ErrSystemdHostControlPreparation)
		}
		delegated[controller] = struct{}{}
	}
	for _, controller := range requiredControllers {
		if _, ok := delegated[controller]; !ok {
			return SystemdHostControlPreparation{}, fmt.Errorf("%w: controller %s is not delegated", ErrSystemdHostControlPreparation, controller)
		}
	}
	if err := ctx.Err(); err != nil {
		return SystemdHostControlPreparation{}, err
	}
	mountInfo, err := readFile("/proc/self/mountinfo")
	if err != nil {
		return SystemdHostControlPreparation{}, fmt.Errorf("%w: read cgroup mount information: %v", ErrSystemdHostControlPreparation, err)
	}
	mount, found, err := findCgroup2Mount(string(mountInfo))
	if err != nil || !found {
		return SystemdHostControlPreparation{}, fmt.Errorf("%w: resolve cgroup v2 mount: %v", ErrSystemdHostControlPreparation, err)
	}
	serviceRoot, err := resolveCgroupDirectory(mount, unit.ControlGroup)
	if err != nil {
		return SystemdHostControlPreparation{}, fmt.Errorf("%w: resolve service cgroup: %v", ErrSystemdHostControlPreparation, err)
	}
	created, err := backend.Prepare(serviceRoot, hostPID)
	if err != nil {
		return SystemdHostControlPreparation{}, fmt.Errorf("%w: %v", ErrSystemdHostControlPreparation, err)
	}
	if err := ctx.Err(); err != nil {
		return SystemdHostControlPreparation{}, err
	}
	after, err := reader.ReadUnit(ctx, unitName)
	if err != nil || after.Name != unit.Name || after.ControlGroup != unit.ControlGroup ||
		after.ActiveState != "active" || !after.Delegate ||
		!sameControllerSet(after.DelegateControllers, unit.DelegateControllers) {
		return SystemdHostControlPreparation{}, fmt.Errorf("%w: systemd unit identity changed during preparation", ErrSystemdHostControlPreparation)
	}
	return SystemdHostControlPreparation{
		UnitName: unitName, ServiceRoot: serviceRoot,
		HostControl: path.Join(serviceRoot, "host-control"),
		HostPID: hostPID, Created: created, Verified: true,
		ActivationAuthorized: false,
	}, nil
}

type osHostControlPreparationBackend struct{}

func (osHostControlPreparationBackend) Prepare(serviceRoot string, hostPID int) (bool, error) {
	serviceFD, err := openDirectoryNoFollow(serviceRoot)
	if err != nil {
		return false, fmt.Errorf("open service cgroup without following symlinks: %w", err)
	}
	defer unix.Close(serviceFD)
	var statfs unix.Statfs_t
	if err := unix.Fstatfs(serviceFD, &statfs); err != nil || uint64(statfs.Type) != uint64(unix.CGROUP2_SUPER_MAGIC) {
		return false, errors.New("service root is not on cgroup v2")
	}
	serviceType, err := readCgroupFile(serviceFD, "cgroup.type")
	if err != nil || serviceType != "domain" {
		return false, errors.New("service root must be a readable domain cgroup")
	}
	pids, err := readCgroupPIDs(serviceFD)
	if err != nil {
		return false, fmt.Errorf("inspect service-root membership: %w", err)
	}
	if len(pids) != 1 || uint64(pids[0]) != uint64(hostPID) {
		return false, errors.New("service root must contain only the current Host before preparation")
	}

	created := false
	if err := unix.Mkdirat(serviceFD, "host-control", 0755); err == nil {
		created = true
	} else if !errors.Is(err, unix.EEXIST) {
		return false, fmt.Errorf("create host-control cgroup: %w", err)
	}
	hostFD, err := unix.Openat(serviceFD, "host-control", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return created, fmt.Errorf("open host-control without following symlinks: %w", err)
	}
	defer unix.Close(hostFD)
	var hostStatfs unix.Statfs_t
	if err := unix.Fstatfs(hostFD, &hostStatfs); err != nil || uint64(hostStatfs.Type) != uint64(unix.CGROUP2_SUPER_MAGIC) {
		return created, errors.New("host-control is not on cgroup v2")
	}
	hostType, err := readCgroupFile(hostFD, "cgroup.type")
	if err != nil || hostType != "domain" {
		return created, errors.New("host-control must be a domain cgroup")
	}
	hostPIDs, err := readCgroupPIDs(hostFD)
	if err != nil {
		return created, fmt.Errorf("inspect host-control membership: %w", err)
	}
	if len(hostPIDs) != 0 {
		return created, errors.New("host-control must be empty before Host self-placement")
	}
	return created, nil
}

// Keep strconv referenced here as a compile-time guard for the PID wire format
// used by the sibling placement implementation.
var _ = strconv.IntSize
var _ = strings.TrimSpace
