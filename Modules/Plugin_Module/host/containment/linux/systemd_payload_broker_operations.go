//go:build linux

package linux

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var (
	ErrSystemdPayloadBrokerOperations = errors.New("systemd payload broker operation failed")
	ErrPayloadBrokerDelegationState   = errors.New("payload cgroup delegation state is partial or unsafe")
	ErrPayloadBrokerRollback          = errors.New("payload cgroup delegation rollback failed")
)

const defaultPayloadKillTimeout = 5 * time.Second

type systemdPayloadBrokerCgroupBackend interface {
	DelegatePayload(cgroupRoot, relativePath string, bootstrapUID, bootstrapGID, payloadUID uint32) error
	KillPayload(context.Context, string, string, uint32, uint32, uint32, time.Duration) error
}

// SystemdPayloadBrokerOperations is the concrete systemd-service backend for
// the broker's two fixed actions. It derives the payload cgroup only from the
// Host-resolved Bootstrap binding and revalidates the live unit before and
// after each operation.
type SystemdPayloadBrokerOperations struct {
	reader      SystemdUnitReader
	cgroupRoot  string
	backend     systemdPayloadBrokerCgroupBackend
	killTimeout time.Duration
}

func NewSystemdPayloadBrokerOperations(reader SystemdUnitReader, cgroupRoot string) (*SystemdPayloadBrokerOperations, error) {
	if reader == nil || !validAbsoluteCleanPath(cgroupRoot) || cgroupRoot == "/" {
		return nil, ErrSystemdPayloadBrokerOperations
	}
	return &SystemdPayloadBrokerOperations{
		reader: reader, cgroupRoot: cgroupRoot,
		backend: osSystemdPayloadBrokerCgroupBackend{}, killTimeout: defaultPayloadKillTimeout,
	}, nil
}

func (o *SystemdPayloadBrokerOperations) CreatePayload(ctx context.Context, runtime PayloadBrokerRuntime) error {
	relative, unit, err := o.resolve(ctx, runtime)
	if err != nil {
		return err
	}
	if err := o.backend.DelegatePayload(o.cgroupRoot, relative, runtime.BootstrapUID, runtime.BootstrapGID, runtime.PayloadUID); err != nil {
		return fmt.Errorf("%w: delegate payload subtree: %v", ErrSystemdPayloadBrokerOperations, err)
	}
	if err := o.verifyUnitUnchanged(ctx, unit); err != nil {
		return errors.Join(ErrSystemdPayloadBrokerOperations, err)
	}
	return nil
}

func (o *SystemdPayloadBrokerOperations) KillPayload(ctx context.Context, runtime PayloadBrokerRuntime) error {
	relative, unit, err := o.resolve(ctx, runtime)
	if err != nil {
		return err
	}
	timeout := o.killTimeout
	if timeout <= 0 {
		timeout = defaultPayloadKillTimeout
	}
	if err := o.backend.KillPayload(ctx, o.cgroupRoot, relative,
		runtime.BootstrapUID, runtime.BootstrapGID, runtime.PayloadUID, timeout); err != nil {
		return fmt.Errorf("%w: terminate payload subtree: %v", ErrSystemdPayloadBrokerOperations, err)
	}
	if err := o.verifyUnitUnchanged(ctx, unit); err != nil {
		return errors.Join(ErrSystemdPayloadBrokerOperations, err)
	}
	return nil
}

func (o *SystemdPayloadBrokerOperations) resolve(ctx context.Context, runtime PayloadBrokerRuntime) (string, SystemdUnitSnapshot, error) {
	if o == nil || o.reader == nil || o.backend == nil || ctx == nil ||
		strings.TrimSpace(runtime.InstanceID) == "" || len(runtime.InstanceID) > 128 ||
		strings.TrimSpace(runtime.OperationID) == "" || len(runtime.OperationID) > 128 ||
		strings.TrimSpace(runtime.HostSessionID) == "" || len(runtime.HostSessionID) > 128 ||
		runtime.Generation < 1 || runtime.DeploymentMode != DeploymentSystemdService ||
		!validSystemdServiceName(runtime.ManagerUnit) || !validCgroupRelativePath(runtime.BootstrapPath) ||
		runtime.BootstrapUID == 0 || runtime.BootstrapGID == 0 || runtime.PayloadUID == 0 ||
		runtime.PayloadGID == 0 || runtime.BootstrapUID == runtime.PayloadUID {
		return "", SystemdUnitSnapshot{}, ErrSystemdPayloadBrokerOperations
	}
	if err := ctx.Err(); err != nil {
		return "", SystemdUnitSnapshot{}, err
	}
	unit, err := o.reader.ReadUnit(ctx, runtime.ManagerUnit)
	if err != nil || !validDelegatedRuntimeUnit(unit, runtime.ManagerUnit) {
		return "", SystemdUnitSnapshot{}, errors.Join(ErrSystemdPayloadBrokerOperations, err)
	}
	relative, err := payloadBrokerCgroupRelativePath(runtime, unit)
	if err != nil {
		return "", SystemdUnitSnapshot{}, err
	}
	return relative, unit, nil
}

func (o *SystemdPayloadBrokerOperations) verifyUnitUnchanged(ctx context.Context, before SystemdUnitSnapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	after, err := o.reader.ReadUnit(ctx, before.Name)
	if err != nil || !sameRuntimeUnit(before, after) {
		return errors.Join(ErrSystemdPayloadBrokerOperations, err)
	}
	return nil
}

func payloadBrokerCgroupRelativePath(runtime PayloadBrokerRuntime, unit SystemdUnitSnapshot) (string, error) {
	if !validCgroupRelativePath(runtime.BootstrapPath) || path.Base(runtime.BootstrapPath) != "bootstrap" ||
		!validAbsoluteCleanPath(unit.ControlGroup) {
		return "", ErrSystemdPayloadBrokerOperations
	}
	runtimeRoot := path.Dir(runtime.BootstrapPath)
	runtimeName := path.Base(runtimeRoot)
	if !strings.HasPrefix(runtimeName, "runtime-") || len(runtimeName) != len("runtime-")+24 {
		return "", ErrSystemdPayloadBrokerOperations
	}
	if _, err := hex.DecodeString(strings.TrimPrefix(runtimeName, "runtime-")); err != nil {
		return "", ErrSystemdPayloadBrokerOperations
	}
	unitRelative := strings.TrimPrefix(unit.ControlGroup, "/")
	if path.Dir(runtimeRoot) != unitRelative {
		return "", ErrSystemdPayloadBrokerOperations
	}
	return path.Join(runtimeRoot, "payload-delegation", "payload"), nil
}

type osSystemdPayloadBrokerCgroupBackend struct{}

type payloadCgroupOwnerTarget struct {
	name string
	fd   int
	uid  uint32
	gid  uint32
	mode uint32
}

func (osSystemdPayloadBrokerCgroupBackend) DelegatePayload(
	cgroupRoot, relativePath string,
	bootstrapUID, bootstrapGID, payloadUID uint32,
) error {
	if !validAbsoluteCleanPath(cgroupRoot) || cgroupRoot == "/" ||
		!validCgroupRelativePath(relativePath) || bootstrapUID == 0 || bootstrapGID == 0 ||
		payloadUID == 0 || payloadUID == bootstrapUID {
		return ErrSystemdPayloadBrokerOperations
	}
	if err := verifyPayloadCgroupParentBoundary(cgroupRoot, relativePath, bootstrapUID, payloadUID); err != nil {
		return err
	}
	fd, err := openPayloadCgroup(cgroupRoot, relativePath)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := verifyCgroupEmpty(fd); err != nil {
		return fmt.Errorf("payload cgroup must be empty before delegation: %w", err)
	}

	var directoryStat unix.Stat_t
	if err := unix.Fstat(fd, &directoryStat); err != nil || directoryStat.Mode&unix.S_IFMT != unix.S_IFDIR ||
		directoryStat.Uid == payloadUID || directoryStat.Mode&0022 != 0 || directoryStat.Mode&0300 != 0300 {
		return errors.Join(ErrPayloadBrokerDelegationState, err)
	}
	targets := make([]payloadCgroupOwnerTarget, 0, 3)
	for _, name := range []string{"cgroup.procs", "cgroup.threads", "cgroup.subtree_control"} {
		controlFD, openErr := unix.Openat(fd, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if openErr != nil {
			closePayloadOwnerTargets(targets)
			return errors.Join(ErrPayloadBrokerDelegationState, openErr)
		}
		var stat unix.Stat_t
		if statErr := unix.Fstat(controlFD, &stat); statErr != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG ||
			stat.Uid == payloadUID || stat.Mode&0022 != 0 || stat.Mode&0200 == 0 {
			_ = unix.Close(controlFD)
			closePayloadOwnerTargets(targets)
			return errors.Join(ErrPayloadBrokerDelegationState, statErr)
		}
		targets = append(targets, payloadCgroupOwnerTarget{name: name, fd: controlFD, uid: stat.Uid, gid: stat.Gid, mode: stat.Mode})
	}
	defer closePayloadOwnerTargets(targets)

	allDelegated, noneDelegated := payloadCgroupOwnershipState(
		directoryStat.Uid, directoryStat.Gid, bootstrapUID, bootstrapGID, targets,
	)
	if allDelegated {
		return nil
	}
	if !noneDelegated {
		return ErrPayloadBrokerDelegationState
	}

	changed := make([]payloadCgroupOwnerTarget, 0, len(targets)+1)
	rollback := func(cause error) error {
		var rollbackErrors []error
		if err := unix.Fchown(fd, int(directoryStat.Uid), int(directoryStat.Gid)); err != nil {
			rollbackErrors = append(rollbackErrors, err)
		}
		for i := len(changed) - 1; i >= 0; i-- {
			target := changed[i]
			if err := unix.Fchown(target.fd, int(target.uid), int(target.gid)); err != nil {
				rollbackErrors = append(rollbackErrors, fmt.Errorf("restore %s ownership: %w", target.name, err))
			}
		}
		if len(rollbackErrors) > 0 {
			return errors.Join(cause, ErrPayloadBrokerRollback, errors.Join(rollbackErrors...))
		}
		return cause
	}
	for _, target := range targets {
		if err := unix.Fchown(target.fd, int(bootstrapUID), int(bootstrapGID)); err != nil {
			return rollback(fmt.Errorf("delegate %s ownership: %w", target.name, err))
		}
		changed = append(changed, target)
	}
	if err := unix.Fchown(fd, int(bootstrapUID), int(bootstrapGID)); err != nil {
		return rollback(fmt.Errorf("delegate payload cgroup directory ownership: %w", err))
	}
	var afterDirectory unix.Stat_t
	if err := unix.Fstat(fd, &afterDirectory); err != nil ||
		afterDirectory.Uid != bootstrapUID || afterDirectory.Gid != bootstrapGID ||
		afterDirectory.Mode&0022 != 0 || afterDirectory.Mode&0300 != 0300 {
		return rollback(errors.Join(ErrPayloadBrokerDelegationState, err))
	}
	for _, target := range targets {
		var after unix.Stat_t
		if err := unix.Fstat(target.fd, &after); err != nil ||
			after.Uid != bootstrapUID || after.Gid != bootstrapGID ||
			after.Uid == payloadUID || after.Mode&0022 != 0 || after.Mode&0200 == 0 {
			return rollback(errors.Join(ErrPayloadBrokerDelegationState, err))
		}
	}
	return nil
}

func (osSystemdPayloadBrokerCgroupBackend) KillPayload(
	ctx context.Context,
	cgroupRoot, relativePath string,
	bootstrapUID, bootstrapGID, payloadUID uint32,
	timeout time.Duration,
) error {
	if ctx == nil || !validAbsoluteCleanPath(cgroupRoot) || cgroupRoot == "/" ||
		!validCgroupRelativePath(relativePath) || bootstrapUID == 0 || bootstrapGID == 0 ||
		payloadUID == 0 || payloadUID == bootstrapUID || timeout <= 0 {
		return ErrSystemdPayloadBrokerOperations
	}
	if err := verifyPayloadCgroupParentBoundary(cgroupRoot, relativePath, bootstrapUID, payloadUID); err != nil {
		return err
	}
	fd, err := openPayloadCgroup(cgroupRoot, relativePath)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := verifyPayloadCgroupDelegation(fd, bootstrapUID, bootstrapGID, payloadUID); err != nil {
		return err
	}
	killFD, err := unix.Openat(fd, "cgroup.kill", unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open payload cgroup.kill: %w", err)
	}
	var killStat unix.Stat_t
	if err := unix.Fstat(killFD, &killStat); err != nil ||
		killStat.Mode&unix.S_IFMT != unix.S_IFREG || killStat.Uid == payloadUID ||
		killStat.Mode&0022 != 0 {
		_ = unix.Close(killFD)
		return errors.Join(ErrPayloadBrokerDelegationState, err)
	}
	killFile := os.NewFile(uintptr(killFD), "cgroup.kill")
	_, writeErr := killFile.WriteString("1")
	closeErr := killFile.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("write payload cgroup.kill: %w", err)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := verifyCgroupEmpty(fd); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return fmt.Errorf("payload subtree did not become empty before deadline: %w", ErrPayloadBrokerDelegationState)
		case <-ticker.C:
		}
	}
}

func openPayloadCgroup(cgroupRoot, relativePath string) (int, error) {
	rootFD, err := openDirectoryNoFollow(cgroupRoot)
	if err != nil {
		return -1, err
	}
	if err := verifyCgroup2FD(rootFD); err != nil {
		_ = unix.Close(rootFD)
		return -1, err
	}
	currentFD := rootFD
	for _, component := range strings.Split(relativePath, "/") {
		nextFD, openErr := openCgroupChild(currentFD, component)
		if currentFD != rootFD {
			_ = unix.Close(currentFD)
		}
		if openErr != nil {
			_ = unix.Close(rootFD)
			return -1, openErr
		}
		currentFD = nextFD
	}
	_ = unix.Close(rootFD)
	return currentFD, nil
}

func verifyPayloadCgroupParentBoundary(cgroupRoot, relativePath string, bootstrapUID, payloadUID uint32) error {
	parentPath := path.Dir(relativePath)
	if parentPath == "." || !validCgroupRelativePath(parentPath) {
		return ErrPayloadBrokerDelegationState
	}
	parentFD, err := openPayloadCgroup(cgroupRoot, parentPath)
	if err != nil {
		return errors.Join(ErrPayloadBrokerDelegationState, err)
	}
	defer unix.Close(parentFD)
	parentPIDs, err := readCgroupPIDs(parentFD)
	if err != nil || len(parentPIDs) != 0 {
		return errors.Join(ErrPayloadBrokerDelegationState, err)
	}

	var directoryStat unix.Stat_t
	if err := unix.Fstat(parentFD, &directoryStat); err != nil {
		return errors.Join(ErrPayloadBrokerDelegationState, err)
	}
	targets := make([]payloadCgroupOwnerTarget, 0, 3)
	for _, name := range []string{"cgroup.procs", "cgroup.threads", "cgroup.subtree_control"} {
		controlFD, openErr := unix.Openat(parentFD, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if openErr != nil {
			closePayloadOwnerTargets(targets)
			return errors.Join(ErrPayloadBrokerDelegationState, openErr)
		}
		var stat unix.Stat_t
		if statErr := unix.Fstat(controlFD, &stat); statErr != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG {
			_ = unix.Close(controlFD)
			closePayloadOwnerTargets(targets)
			return errors.Join(ErrPayloadBrokerDelegationState, statErr)
		}
		targets = append(targets, payloadCgroupOwnerTarget{name: name, fd: controlFD, uid: stat.Uid, gid: stat.Gid, mode: stat.Mode})
	}
	defer closePayloadOwnerTargets(targets)
	if !payloadCgroupParentBoundarySafe(directoryStat.Uid, directoryStat.Mode, bootstrapUID, payloadUID, targets) {
		return ErrPayloadBrokerDelegationState
	}
	return nil
}

func payloadCgroupParentBoundarySafe(
	directoryUID, directoryMode, bootstrapUID, payloadUID uint32,
	targets []payloadCgroupOwnerTarget,
) bool {
	if directoryUID == bootstrapUID || directoryUID == payloadUID ||
		directoryMode&unix.S_IFMT != unix.S_IFDIR || directoryMode&0022 != 0 || directoryMode&0300 != 0300 {
		return false
	}
	for _, target := range targets {
		if target.uid == bootstrapUID || target.uid == payloadUID ||
			target.mode&unix.S_IFMT != unix.S_IFREG || target.mode&0022 != 0 || target.mode&0200 == 0 {
			return false
		}
	}
	return true
}

func verifyPayloadCgroupDelegation(fd int, bootstrapUID, bootstrapGID, payloadUID uint32) error {
	var directoryStat unix.Stat_t
	if err := unix.Fstat(fd, &directoryStat); err != nil ||
		directoryStat.Mode&unix.S_IFMT != unix.S_IFDIR ||
		directoryStat.Uid != bootstrapUID || directoryStat.Gid != bootstrapGID {
		return errors.Join(ErrPayloadBrokerDelegationState, err)
	}
	for _, name := range []string{"cgroup.procs", "cgroup.threads", "cgroup.subtree_control"} {
		controlFD, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			return errors.Join(ErrPayloadBrokerDelegationState, err)
		}
		var stat unix.Stat_t
		statErr := unix.Fstat(controlFD, &stat)
		_ = unix.Close(controlFD)
		if statErr != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG ||
			stat.Uid != bootstrapUID || stat.Gid != bootstrapGID || stat.Uid == payloadUID {
			return errors.Join(ErrPayloadBrokerDelegationState, statErr)
		}
	}
	return nil
}

func payloadCgroupOwnershipState(
	directoryUID, directoryGID, bootstrapUID, bootstrapGID uint32,
	targets []payloadCgroupOwnerTarget,
) (allDelegated, noneDelegated bool) {
	allDelegated = directoryUID == bootstrapUID && directoryGID == bootstrapGID
	noneDelegated = directoryUID != bootstrapUID
	for _, target := range targets {
		allDelegated = allDelegated && target.uid == bootstrapUID && target.gid == bootstrapGID
		// A Bootstrap-owned file with a mismatched group is still partially
		// delegated because owner write permission may already be effective.
		noneDelegated = noneDelegated && target.uid != bootstrapUID
	}
	return allDelegated, noneDelegated
}

func closePayloadOwnerTargets(targets []payloadCgroupOwnerTarget) {
	for _, target := range targets {
		_ = unix.Close(target.fd)
	}
}

var _ PayloadBrokerOperations = (*SystemdPayloadBrokerOperations)(nil)
