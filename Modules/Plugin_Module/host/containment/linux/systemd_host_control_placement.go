//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

var ErrSystemdHostControlPlacement = errors.New("systemd Host-control placement failed")

// SystemdHostControlPlacement reports the verified location of the current Host
// process. It is a startup prerequisite, never an activation authorization.
type SystemdHostControlPlacement struct {
	UnitName             string
	ServiceRoot          string
	HostControl          string
	HostPID              int
	AlreadyPlaced        bool
	PlacementVerified    bool
	ControllersEnabled   bool
	EnabledControllers   []string
	ActivationAuthorized bool
}
type hostControlPlacementBackend interface {
	Place(serviceRoot, hostControl string, pid int, alreadyPlaced bool) error
}

// PlaceCurrentHostInSystemdControl moves the current Host process from the
// exact delegated service root into its host-control child. Call
// PrepareSystemdHostControl first so the child exists and has been verified.
// The operation is idempotent and fails closed: it never creates cgroups,
// enables controllers, or moves other PIDs.
//
// Host composition must call this before enabling domain controllers or
// constructing/starting any Bootstrap or Plugin worker.
func PlaceCurrentHostInSystemdControl(ctx context.Context, reader SystemdUnitReader, unitName string) (SystemdHostControlPlacement, error) {
	return placeCurrentHostInSystemdControl(ctx, reader, unitName, os.Getpid(), os.ReadFile, osHostControlPlacementBackend{})
}

type hostControlReadFile func(string) ([]byte, error)

func placeCurrentHostInSystemdControl(ctx context.Context, reader SystemdUnitReader, unitName string, hostPID int, readFile hostControlReadFile, backend hostControlPlacementBackend) (SystemdHostControlPlacement, error) {
	if ctx == nil || reader == nil || readFile == nil || backend == nil || hostPID <= 0 || !validSystemdServiceName(unitName) {
		return SystemdHostControlPlacement{}, ErrSystemdHostControlPlacement
	}
	if err := ctx.Err(); err != nil {
		return SystemdHostControlPlacement{}, err
	}
	unit, err := reader.ReadUnit(ctx, unitName)
	if err != nil {
		return SystemdHostControlPlacement{}, fmt.Errorf("%w: read live systemd unit: %v", ErrSystemdHostControlPlacement, err)
	}
	if unit.Name != unitName || unit.ActiveState != "active" || !unit.Delegate || !validAbsoluteCleanPath(unit.ControlGroup) {
		return SystemdHostControlPlacement{}, fmt.Errorf("%w: exact active delegated unit is not verified", ErrSystemdHostControlPlacement)
	}
	delegated := make(map[string]struct{}, len(unit.DelegateControllers))
	for _, controller := range unit.DelegateControllers {
		if controller == "" {
			return SystemdHostControlPlacement{}, fmt.Errorf("%w: invalid delegated controller list", ErrSystemdHostControlPlacement)
		}
		if _, exists := delegated[controller]; exists {
			return SystemdHostControlPlacement{}, fmt.Errorf("%w: duplicate delegated controller", ErrSystemdHostControlPlacement)
		}
		delegated[controller] = struct{}{}
	}
	for _, controller := range requiredControllers {
		if _, ok := delegated[controller]; !ok {
			return SystemdHostControlPlacement{}, fmt.Errorf("%w: controller %s is not delegated", ErrSystemdHostControlPlacement, controller)
		}
	}
	if err := ctx.Err(); err != nil {
		return SystemdHostControlPlacement{}, err
	}

	mountInfo, err := readFile("/proc/self/mountinfo")
	if err != nil {
		return SystemdHostControlPlacement{}, fmt.Errorf("%w: read cgroup mount information: %v", ErrSystemdHostControlPlacement, err)
	}
	mount, found, err := findCgroup2Mount(string(mountInfo))
	if err != nil || !found {
		return SystemdHostControlPlacement{}, fmt.Errorf("%w: resolve cgroup v2 mount: %v", ErrSystemdHostControlPlacement, err)
	}
	currentData, err := readFile("/proc/self/cgroup")
	if err != nil {
		return SystemdHostControlPlacement{}, fmt.Errorf("%w: read current Host cgroup membership: %v", ErrSystemdHostControlPlacement, err)
	}
	currentPath, err := unifiedCgroupPath(string(currentData))
	if err != nil {
		return SystemdHostControlPlacement{}, fmt.Errorf("%w: parse current Host cgroup membership: %v", ErrSystemdHostControlPlacement, err)
	}

	serviceRoot, err := resolveCgroupDirectory(mount, unit.ControlGroup)
	if err != nil {
		return SystemdHostControlPlacement{}, fmt.Errorf("%w: resolve systemd service cgroup: %v", ErrSystemdHostControlPlacement, err)
	}
	hostControlPath := path.Join(unit.ControlGroup, "host-control")
	hostControl, err := resolveCgroupDirectory(mount, hostControlPath)
	if err != nil {
		return SystemdHostControlPlacement{}, fmt.Errorf("%w: resolve Host-control cgroup: %v", ErrSystemdHostControlPlacement, err)
	}
	alreadyPlaced := currentPath == hostControlPath
	if currentPath != unit.ControlGroup && !alreadyPlaced {
		return SystemdHostControlPlacement{}, fmt.Errorf("%w: Host must start directly in the exact systemd service cgroup", ErrSystemdHostControlPlacement)
	}
	if err := ctx.Err(); err != nil {
		return SystemdHostControlPlacement{}, err
	}
	if err := backend.Place(serviceRoot, hostControl, hostPID, alreadyPlaced); err != nil {
		return SystemdHostControlPlacement{}, fmt.Errorf("%w: %v", ErrSystemdHostControlPlacement, err)
	}

	// Re-read manager state after the mutation so a unit restart/rebind during
	// placement cannot be mistaken for a successful placement in the old unit.
	afterUnit, err := reader.ReadUnit(ctx, unitName)
	if err != nil || afterUnit.Name != unit.Name || afterUnit.ControlGroup != unit.ControlGroup ||
		afterUnit.ActiveState != "active" || !afterUnit.Delegate ||
		!sameControllerSet(afterUnit.DelegateControllers, unit.DelegateControllers) {
		return SystemdHostControlPlacement{}, fmt.Errorf("%w: systemd unit identity changed during Host placement", ErrSystemdHostControlPlacement)
	}

	// A successful cgroup.procs write is insufficient; verify kernel membership.
	afterData, err := readFile("/proc/self/cgroup")
	if err != nil {
		return SystemdHostControlPlacement{}, fmt.Errorf("%w: verify post-move Host membership: %v", ErrSystemdHostControlPlacement, err)
	}
	afterPath, err := unifiedCgroupPath(string(afterData))
	if err != nil || afterPath != hostControlPath {
		return SystemdHostControlPlacement{}, fmt.Errorf("%w: kernel membership did not resolve to host-control", ErrSystemdHostControlPlacement)
	}
	return SystemdHostControlPlacement{
		UnitName: unitName, ServiceRoot: serviceRoot, HostControl: hostControl,
		HostPID: hostPID, AlreadyPlaced: alreadyPlaced, PlacementVerified: true,
		ActivationAuthorized: false,
	}, nil
}

type osHostControlPlacementBackend struct{}

func (osHostControlPlacementBackend) Place(serviceRoot, hostControl string, pid int, alreadyPlaced bool) error {
	serviceFD, err := openDirectoryNoFollow(serviceRoot)
	if err != nil {
		return fmt.Errorf("open service cgroup without following symlinks: %w", err)
	}
	defer unix.Close(serviceFD)
	hostFD, err := openDirectoryNoFollow(hostControl)
	if err != nil {
		return fmt.Errorf("open host-control cgroup without following symlinks: %w", err)
	}
	defer unix.Close(hostFD)

	for _, fd := range []int{serviceFD, hostFD} {
		var statfs unix.Statfs_t
		if err := unix.Fstatfs(fd, &statfs); err != nil || uint64(statfs.Type) != uint64(unix.CGROUP2_SUPER_MAGIC) {
			return errors.New("service and host-control paths must be on cgroup v2")
		}
	}
	serviceType, err := readCgroupFile(serviceFD, "cgroup.type")
	if err != nil || serviceType != "domain" {
		return errors.New("service root must be a readable domain cgroup")
	}
	hostType, err := readCgroupFile(hostFD, "cgroup.type")
	if err != nil || hostType != "domain" {
		return errors.New("host-control must be a pre-created domain cgroup")
	}
	servicePIDs, err := readCgroupPIDs(serviceFD)
	if err != nil {
		return fmt.Errorf("inspect service-root process membership: %w", err)
	}
	hostPIDs, err := readCgroupPIDs(hostFD)
	if err != nil {
		return fmt.Errorf("inspect host-control process membership: %w", err)
	}
	if alreadyPlaced {
		if len(servicePIDs) != 0 || !containsPID(hostPIDs, pid) {
			return errors.New("existing Host-control placement is inconsistent")
		}
		return nil
	}
	if len(servicePIDs) != 1 || servicePIDs[0] != uint32(pid) || len(hostPIDs) != 0 {
		return errors.New("service root must contain only the current Host and host-control must be empty")
	}

	fileFD, err := unix.Openat(hostFD, "cgroup.procs", unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open host-control cgroup.procs: %w", err)
	}
	value := strconv.Itoa(pid)
	n, writeErr := unix.Write(fileFD, []byte(value))
	closeErr := unix.Close(fileFD)
	if writeErr != nil || n != len(value) || closeErr != nil {
		return errors.Join(writeErr, closeErr, errors.New("incomplete Host cgroup placement write"))
	}
	servicePIDs, err = readCgroupPIDs(serviceFD)
	if err != nil || len(servicePIDs) != 0 {
		return errors.New("service root is not empty after Host placement")
	}
	hostPIDs, err = readCgroupPIDs(hostFD)
	if err != nil || !containsPID(hostPIDs, pid) {
		return errors.New("Host PID is not visible in host-control after placement")
	}
	return nil
}

func readCgroupFile(directoryFD int, name string) (string, error) {
	fd, err := unix.Openat(directoryFD, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	file := os.NewFile(uintptr(fd), name)
	data, readErr := io.ReadAll(io.LimitReader(file, 1<<20))
	closeErr := file.Close()
	if readErr != nil || closeErr != nil {
		return "", errors.Join(readErr, closeErr)
	}
	return strings.TrimSpace(string(data)), nil
}

func readCgroupPIDs(directoryFD int) ([]uint32, error) {
	value, err := readCgroupFile(directoryFD, "cgroup.procs")
	if err != nil {
		return nil, err
	}
	return parseCgroupProcesses(value)
}

func containsPID(pids []uint32, pid int) bool {
	for _, candidate := range pids {
		if uint64(candidate) == uint64(pid) {
			return true
		}
	}
	return false
}

func sameControllerSet(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	seen := make(map[string]struct{}, len(left))
	for _, value := range left {
		seen[value] = struct{}{}
	}
	for _, value := range right {
		if _, ok := seen[value]; !ok {
			return false
		}
	}
	return true
}
