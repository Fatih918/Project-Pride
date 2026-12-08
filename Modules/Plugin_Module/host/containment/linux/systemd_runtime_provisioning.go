//go:build linux

package linux

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var ErrSystemdRuntimeCgroupProvisioning = errors.New("systemd runtime cgroup provisioning failed")

// CgroupIODeviceLimit is a trusted Host policy for one block device. Zero
// fields are omitted (unlimited); at least one limit must be non-zero.
type CgroupIODeviceLimit struct {
	Major uint32
	Minor uint32
	RBPS  uint64
	WBPS  uint64
	RIOPS uint64
	WIOPS uint64
}

// CgroupResourceLimits is supplied by trusted Host configuration, never by a
// Plugin manifest or RuntimeStartRequest. Limits apply at runtime-root and
// therefore constrain Bootstrap and every payload descendant.
type CgroupResourceLimits struct {
	CPUQuotaMicros  uint64
	CPUPeriodMicros uint64
	MemoryMaxBytes  uint64
	PIDsMax         uint64
	IODevices       []CgroupIODeviceLimit
}

func (l CgroupResourceLimits) Validate() error {
	if l.CPUQuotaMicros == 0 || l.CPUPeriodMicros < 1000 || l.CPUPeriodMicros > 1000000 ||
		l.MemoryMaxBytes == 0 || l.PIDsMax == 0 || len(l.IODevices) == 0 {
		return ErrSystemdRuntimeCgroupProvisioning
	}
	seen := make(map[[2]uint32]struct{}, len(l.IODevices))
	for _, device := range l.IODevices {
		key := [2]uint32{device.Major, device.Minor}
		if _, ok := seen[key]; ok || (device.Major == 0 && device.Minor == 0) ||
			(device.RBPS == 0 && device.WBPS == 0 && device.RIOPS == 0 && device.WIOPS == 0) {
			return ErrSystemdRuntimeCgroupProvisioning
		}
		seen[key] = struct{}{}
	}
	return nil
}

type systemdRuntimeCgroupBackend interface {
	Provision(serviceRoot, runtimeName, hostControl string, hostPID int, limits CgroupResourceLimits) error
	Verify(serviceRoot, runtimeName, hostControl string, hostPID int, limits CgroupResourceLimits) error
	Remove(serviceRoot, runtimeName string) error
}

// SystemdCgroupProvisioningManager creates a generation-scoped runtime
// subtree beneath an exact live delegated systemd unit. cgroupRoot is a
// trusted cgroup2 mount path supplied by Host composition.
type SystemdCgroupProvisioningManager struct {
	reader         SystemdUnitReader
	cgroupRoot     string
	backend        systemdRuntimeCgroupBackend
	readHostCgroup func() ([]byte, error)
}

func NewSystemdCgroupProvisioningManager(reader SystemdUnitReader, cgroupRoot string) (*SystemdCgroupProvisioningManager, error) {
	if reader == nil || !validAbsoluteCleanPath(cgroupRoot) || cgroupRoot == "/" {
		return nil, ErrSystemdRuntimeCgroupProvisioning
	}
	return &SystemdCgroupProvisioningManager{reader: reader, cgroupRoot: cgroupRoot, backend: osSystemdRuntimeCgroupBackend{}, readHostCgroup: func() ([]byte, error) { return os.ReadFile("/proc/self/cgroup") }}, nil
}

func (m *SystemdCgroupProvisioningManager) Provision(ctx context.Context, request CgroupProvisionRequest) (ProvisionedCgroup, error) {
	if err := m.validateRequest(ctx, request); err != nil {
		return ProvisionedCgroup{}, err
	}
	unit, err := m.reader.ReadUnit(ctx, request.ManagerUnit)
	if err != nil || !validDelegatedRuntimeUnit(unit, request.ManagerUnit) {
		return ProvisionedCgroup{}, fmt.Errorf("%w: exact active delegated unit unavailable", ErrSystemdRuntimeCgroupProvisioning)
	}
	if err := m.verifyHostControl(ctx, unit); err != nil {
		return ProvisionedCgroup{}, err
	}
	runtimeName := runtimeCgroupName(request)
	if err := m.backend.Provision(path.Join(m.cgroupRoot, strings.TrimPrefix(unit.ControlGroup, "/")), runtimeName, "host-control", os.Getpid(), request.ResourceLimits); err != nil {
		return ProvisionedCgroup{}, fmt.Errorf("%w: create runtime subtree: %v", ErrSystemdRuntimeCgroupProvisioning, err)
	}
	after, err := m.reader.ReadUnit(ctx, request.ManagerUnit)
	if err != nil || !sameRuntimeUnit(unit, after) {
		rollbackErr := m.backend.Remove(path.Join(m.cgroupRoot, strings.TrimPrefix(unit.ControlGroup, "/")), runtimeName)
		if rollbackErr != nil {
			return ProvisionedCgroup{}, errors.Join(
				fmt.Errorf("%w: systemd unit identity changed during provisioning", ErrSystemdRuntimeCgroupProvisioning),
				fmt.Errorf("%w: runtime cgroup rollback failed: %v", ErrCgroupProvisioningRollback, rollbackErr),
			)
		}
		return ProvisionedCgroup{}, fmt.Errorf("%w: systemd unit identity changed during provisioning", ErrSystemdRuntimeCgroupProvisioning)
	}
	relative := path.Join(strings.TrimPrefix(unit.ControlGroup, "/"), runtimeName, "bootstrap")
	return ProvisionedCgroup{RelativePath: relative, ManagerUnit: request.ManagerUnit}, nil
}

func (m *SystemdCgroupProvisioningManager) Verify(ctx context.Context, request CgroupProvisionRequest, provisioned ProvisionedCgroup) error {
	if err := m.validateRequest(ctx, request); err != nil || provisioned.ManagerUnit != request.ManagerUnit ||
		!validCgroupRelativePath(provisioned.RelativePath) {
		return ErrSystemdRuntimeCgroupProvisioning
	}
	unit, err := m.reader.ReadUnit(ctx, request.ManagerUnit)
	if err != nil || !validDelegatedRuntimeUnit(unit, request.ManagerUnit) {
		return fmt.Errorf("%w: exact active delegated unit unavailable", ErrSystemdRuntimeCgroupProvisioning)
	}
	runtimeName := runtimeCgroupName(request)
	expected := path.Join(strings.TrimPrefix(unit.ControlGroup, "/"), runtimeName, "bootstrap")
	if provisioned.RelativePath != expected {
		return ErrSystemdRuntimeCgroupProvisioning
	}
	if err := m.verifyHostControl(ctx, unit); err != nil {
		return err
	}
	serviceRoot := path.Join(m.cgroupRoot, strings.TrimPrefix(unit.ControlGroup, "/"))
	if err := m.backend.Verify(serviceRoot, runtimeName, "host-control", os.Getpid(), request.ResourceLimits); err != nil {
		return fmt.Errorf("%w: kernel read-back verification: %v", ErrSystemdRuntimeCgroupProvisioning, err)
	}
	after, err := m.reader.ReadUnit(ctx, request.ManagerUnit)
	if err != nil || !sameRuntimeUnit(unit, after) {
		return fmt.Errorf("%w: systemd unit identity changed during verification", ErrSystemdRuntimeCgroupProvisioning)
	}
	return nil
}

func (m *SystemdCgroupProvisioningManager) Remove(ctx context.Context, request CgroupProvisionRequest, provisioned ProvisionedCgroup) error {
	if m == nil || m.reader == nil || m.backend == nil || ctx == nil ||
		request.Identity.Validate() != nil || strings.TrimSpace(request.OperationID) == "" ||
		strings.TrimSpace(request.HostSessionID) == "" || request.Generation < 1 ||
		request.DeploymentMode != DeploymentSystemdService || !validSystemdServiceName(request.ManagerUnit) ||
		provisioned.ManagerUnit != request.ManagerUnit || !validCgroupRelativePath(provisioned.RelativePath) {
		return ErrSystemdRuntimeCgroupProvisioning
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	unit, err := m.reader.ReadUnit(ctx, request.ManagerUnit)
	if err != nil || !validDelegatedRuntimeUnit(unit, request.ManagerUnit) {
		return fmt.Errorf("%w: cannot verify unit before removal", ErrSystemdRuntimeCgroupProvisioning)
	}
	runtimeName := runtimeCgroupName(request)
	expected := path.Join(strings.TrimPrefix(unit.ControlGroup, "/"), runtimeName, "bootstrap")
	if provisioned.RelativePath != expected {
		return ErrSystemdRuntimeCgroupProvisioning
	}
	return m.backend.Remove(path.Join(m.cgroupRoot, strings.TrimPrefix(unit.ControlGroup, "/")), runtimeName)
}

func (m *SystemdCgroupProvisioningManager) validateRequest(ctx context.Context, request CgroupProvisionRequest) error {
	if m == nil || ctx == nil || request.Validate() != nil || request.Generation < 1 ||
		request.DeploymentMode != DeploymentSystemdService ||
		request.ResourceLimits.Validate() != nil {
		return ErrSystemdRuntimeCgroupProvisioning
	}
	return ctx.Err()
}

func (m *SystemdCgroupProvisioningManager) verifyHostControl(ctx context.Context, unit SystemdUnitSnapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.readHostCgroup == nil {
		return ErrSystemdRuntimeCgroupProvisioning
	}
	membership, err := m.readHostCgroup()
	if err != nil {
		return fmt.Errorf("%w: read Host membership: %v", ErrSystemdRuntimeCgroupProvisioning, err)
	}
	hostPath, err := unifiedCgroupPath(string(membership))
	if err != nil || hostPath != path.Join(unit.ControlGroup, "host-control") {
		return fmt.Errorf("%w: Host is not in exact host-control cgroup", ErrSystemdRuntimeCgroupProvisioning)
	}
	return nil
}

func validDelegatedRuntimeUnit(unit SystemdUnitSnapshot, expected string) bool {
	if unit.Name != expected || unit.ActiveState != "active" || !unit.Delegate ||
		!validAbsoluteCleanPath(unit.ControlGroup) {
		return false
	}
	available := make(map[string]struct{}, len(unit.DelegateControllers))
	for _, controller := range unit.DelegateControllers {
		if !validControllerName(controller) {
			return false
		}
		if _, exists := available[controller]; exists {
			return false
		}
		available[controller] = struct{}{}
	}
	for _, controller := range requiredControllers {
		if _, ok := available[controller]; !ok {
			return false
		}
	}
	return true
}

func sameRuntimeUnit(before, after SystemdUnitSnapshot) bool {
	return before.Name == after.Name && before.ControlGroup == after.ControlGroup &&
		before.MainPID == after.MainPID && after.ActiveState == "active" && after.Delegate &&
		sameControllerSet(before.DelegateControllers, after.DelegateControllers)
}

func runtimeCgroupName(request CgroupProvisionRequest) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d\x00%s", request.Identity.InstanceID, request.OperationID, request.Generation, request.HostSessionID)))
	return "runtime-" + hex.EncodeToString(sum[:12])
}

type osSystemdRuntimeCgroupBackend struct{}

func (osSystemdRuntimeCgroupBackend) Provision(serviceRoot, runtimeName, hostControl string, hostPID int, limits CgroupResourceLimits) error {
	if limits.Validate() != nil || !validCgroupComponent(runtimeName) {
		return ErrSystemdRuntimeCgroupProvisioning
	}
	serviceFD, err := openDirectoryNoFollow(serviceRoot)
	if err != nil {
		return err
	}
	defer unix.Close(serviceFD)
	if err := verifyCgroup2FD(serviceFD); err != nil {
		return err
	}
	if err := verifyHostOnlyInChild(serviceFD, hostControl, hostPID); err != nil {
		return err
	}
	if err := verifyRequiredSubtreeControllers(serviceFD); err != nil {
		return err
	}
	if err := mkdirCgroupChild(serviceFD, runtimeName); err != nil {
		return err
	}
	runtimeFD, err := openCgroupChild(serviceFD, runtimeName)
	if err != nil {
		cleanupErr := unix.Unlinkat(serviceFD, runtimeName, unix.AT_REMOVEDIR)
		if cleanupErr != nil {
			return errors.Join(err, fmt.Errorf("%w: remove empty runtime root: %v", ErrCgroupProvisioningRollback, cleanupErr))
		}
		return err
	}
	defer unix.Close(runtimeFD)
	if err := writeRuntimeLimits(runtimeFD, limits); err != nil {
		return rollbackRuntimeRoot(serviceFD, runtimeFD, runtimeName, err)
	}
	for _, child := range []string{"bootstrap", "payload-delegation"} {
		if err := mkdirCgroupChild(runtimeFD, child); err != nil {
			return rollbackRuntimeRoot(serviceFD, runtimeFD, runtimeName, err)
		}
	}
	delegationFD, err := openCgroupChild(runtimeFD, "payload-delegation")
	if err != nil {
		return rollbackRuntimeRoot(serviceFD, runtimeFD, runtimeName, err)
	}
	err = mkdirCgroupChild(delegationFD, "payload")
	_ = unix.Close(delegationFD)
	if err != nil {
		return rollbackRuntimeRoot(serviceFD, runtimeFD, runtimeName, err)
	}
	return nil
}

func (osSystemdRuntimeCgroupBackend) Verify(serviceRoot, runtimeName, hostControl string, hostPID int, limits CgroupResourceLimits) error {
	if limits.Validate() != nil || !validCgroupComponent(runtimeName) {
		return ErrSystemdRuntimeCgroupProvisioning
	}
	serviceFD, err := openDirectoryNoFollow(serviceRoot)
	if err != nil {
		return err
	}
	defer unix.Close(serviceFD)
	if err := verifyCgroup2FD(serviceFD); err != nil {
		return err
	}
	if err := verifyHostOnlyInChild(serviceFD, hostControl, hostPID); err != nil {
		return err
	}
	if err := verifyRequiredSubtreeControllers(serviceFD); err != nil {
		return err
	}
	runtimeFD, err := openCgroupChild(serviceFD, runtimeName)
	if err != nil {
		return err
	}
	defer unix.Close(runtimeFD)
	if err := verifyCgroupDomain(runtimeFD); err != nil {
		return err
	}
	if err := verifyCgroupKillWritable(runtimeFD); err != nil {
		return err
	}
	if err := verifyCgroupEmpty(runtimeFD); err != nil {
		return err
	}
	if err := verifyRuntimeLimits(runtimeFD, limits); err != nil {
		return err
	}
	for _, child := range []string{"bootstrap", "payload-delegation"} {
		fd, openErr := openCgroupChild(runtimeFD, child)
		if openErr != nil {
			return openErr
		}
		if verifyErr := verifyCgroupDomain(fd); verifyErr != nil {
			_ = unix.Close(fd)
			return verifyErr
		}
		if child == "bootstrap" {
			if verifyErr := verifyCgroupKillWritable(fd); verifyErr != nil {
				_ = unix.Close(fd)
				return verifyErr
			}
		}
		if verifyErr := verifyCgroupEmpty(fd); verifyErr != nil {
			_ = unix.Close(fd)
			return verifyErr
		}
		_ = unix.Close(fd)
	}
	delegationFD, err := openCgroupChild(runtimeFD, "payload-delegation")
	if err != nil {
		return err
	}
	defer unix.Close(delegationFD)
	payloadFD, err := openCgroupChild(delegationFD, "payload")
	if err != nil {
		return err
	}
	defer unix.Close(payloadFD)
	if err := verifyCgroupDomain(payloadFD); err != nil {
		return err
	}
	return verifyCgroupEmpty(payloadFD)
}

func (backend osSystemdRuntimeCgroupBackend) Remove(serviceRoot, runtimeName string) error {
	return backend.RemoveContext(context.Background(), serviceRoot, runtimeName)
}

// RemoveContext terminates and removes one generation-scoped cgroup subtree.
// The service root is a trusted path derived from the configured cgroup2 mount
// and the live systemd unit; runtimeName is recomputed from durable identity.
func (osSystemdRuntimeCgroupBackend) RemoveContext(ctx context.Context, serviceRoot, runtimeName string) error {
	if ctx == nil || !validAbsoluteCleanPath(serviceRoot) || !validCgroupComponent(runtimeName) {
		return ErrSystemdRuntimeCgroupProvisioning
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	serviceFD, err := openDirectoryNoFollow(serviceRoot)
	if err != nil {
		return err
	}
	defer unix.Close(serviceFD)
	if err := verifyCgroup2FD(serviceFD); err != nil {
		return err
	}
	runtimeFD, err := openCgroupChild(serviceFD, runtimeName)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := verifyCgroupDomain(runtimeFD); err != nil {
		_ = unix.Close(runtimeFD)
		return err
	}
	if err := killAndVerifyCgroupTreeContext(ctx, runtimeFD); err != nil {
		_ = unix.Close(runtimeFD)
		return err
	}
	if err := removeRuntimeChildren(runtimeFD); err != nil {
		_ = unix.Close(runtimeFD)
		return err
	}
	if err := verifyCgroupEmpty(runtimeFD); err != nil {
		_ = unix.Close(runtimeFD)
		return err
	}
	_ = unix.Close(runtimeFD)
	if err := ctx.Err(); err != nil {
		return err
	}
	return unix.Unlinkat(serviceFD, runtimeName, unix.AT_REMOVEDIR)
}

func validCgroupComponent(value string) bool {
	return value != "" && value != "." && value != ".." && !strings.ContainsAny(value, "/\\\x00")
}

func verifyCgroup2FD(fd int) error {
	var stat unix.Statfs_t
	if err := unix.Fstatfs(fd, &stat); err != nil || uint64(stat.Type) != uint64(unix.CGROUP2_SUPER_MAGIC) {
		return errors.New("directory is not on cgroup v2")
	}
	return verifyCgroupDomain(fd)
}

func verifyCgroupDomain(fd int) error {
	value, err := readCgroupFile(fd, "cgroup.type")
	if err != nil || value != "domain" {
		return errors.New("cgroup node is not a readable domain cgroup")
	}
	return nil
}

func verifyCgroupKillWritable(fd int) error {
	killFD, err := unix.Openat(fd, "cgroup.kill", unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("bootstrap cgroup.kill is not writable: %w", err)
	}
	return unix.Close(killFD)
}

func verifyCgroupEmpty(fd int) error {
	pids, err := readCgroupPIDs(fd)
	if err != nil || len(pids) != 0 {
		return errors.New("cgroup node is not empty")
	}
	events, err := readCgroupFile(fd, "cgroup.events")
	if err != nil {
		return err
	}
	populated, err := parseCgroupPopulated(events)
	if err != nil || populated != 0 {
		return errors.New("cgroup subtree is populated or unknown")
	}
	return nil
}

func verifyRequiredSubtreeControllers(serviceFD int) error {
	contents, err := readCgroupFile(serviceFD, "cgroup.subtree_control")
	if err != nil {
		return fmt.Errorf("read delegated service-root subtree controllers: %w", err)
	}
	enabled, err := parseControllerSet(contents, true)
	if err != nil {
		return fmt.Errorf("parse delegated service-root subtree controllers: %w", err)
	}
	for _, controller := range requiredControllers {
		if _, ok := enabled[controller]; !ok {
			return fmt.Errorf("delegated service root does not expose controller %s", controller)
		}
	}
	return nil
}

func verifyHostOnlyInChild(serviceFD int, child string, hostPID int) error {
	servicePIDs, err := readCgroupPIDs(serviceFD)
	if err != nil || len(servicePIDs) != 0 {
		return errors.New("delegated service root must have no direct processes")
	}
	hostFD, err := openCgroupChild(serviceFD, child)
	if err != nil {
		return err
	}
	defer unix.Close(hostFD)
	pids, err := readCgroupPIDs(hostFD)
	if err != nil || len(pids) != 1 || pids[0] != uint32(hostPID) {
		return errors.New("host-control must contain only the current Host PID")
	}
	return nil
}

func mkdirCgroupChild(parentFD int, name string) error {
	if !validCgroupComponent(name) {
		return ErrSystemdRuntimeCgroupProvisioning
	}
	if err := unix.Mkdirat(parentFD, name, 0755); err != nil {
		return err
	}
	fd, err := openCgroupChild(parentFD, name)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	return verifyCgroup2FD(fd)
}

func openCgroupChild(parentFD int, name string) (int, error) {
	if !validCgroupComponent(name) {
		return -1, ErrSystemdRuntimeCgroupProvisioning
	}
	fd, err := unix.Openat(parentFD, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return -1, err
	}
	if err := verifyCgroup2FD(fd); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func writeRuntimeLimits(fd int, limits CgroupResourceLimits) error {
	cpu := fmt.Sprintf("%d %d", limits.CPUQuotaMicros, limits.CPUPeriodMicros)
	if err := writeCgroupFile(fd, "cpu.max", cpu); err != nil {
		return err
	}
	if err := writeCgroupFile(fd, "memory.max", strconv.FormatUint(limits.MemoryMaxBytes, 10)); err != nil {
		return err
	}
	if err := writeCgroupFile(fd, "pids.max", strconv.FormatUint(limits.PIDsMax, 10)); err != nil {
		return err
	}
	for _, device := range limits.IODevices {
		fields := []string{fmt.Sprintf("%d:%d", device.Major, device.Minor)}
		for _, field := range []struct {
			name  string
			value uint64
		}{
			{"rbps", device.RBPS}, {"wbps", device.WBPS}, {"riops", device.RIOPS}, {"wiops", device.WIOPS},
		} {
			if field.value > 0 {
				fields = append(fields, field.name+"="+strconv.FormatUint(field.value, 10))
			}
		}
		if err := writeCgroupFile(fd, "io.max", strings.Join(fields, " ")); err != nil {
			return err
		}
	}
	return nil
}

func verifyRuntimeLimits(fd int, limits CgroupResourceLimits) error {
	checks := []struct{ name, want string }{
		{"cpu.max", fmt.Sprintf("%d %d", limits.CPUQuotaMicros, limits.CPUPeriodMicros)},
		{"memory.max", strconv.FormatUint(limits.MemoryMaxBytes, 10)},
		{"pids.max", strconv.FormatUint(limits.PIDsMax, 10)},
	}
	for _, check := range checks {
		got, err := readCgroupFile(fd, check.name)
		if err != nil || strings.TrimSpace(got) != check.want {
			return fmt.Errorf("%s read-back mismatch", check.name)
		}
	}
	ioText, err := readCgroupFile(fd, "io.max")
	if err != nil {
		return err
	}
	for _, device := range limits.IODevices {
		lineFound := false
		for _, line := range strings.Split(strings.TrimSpace(ioText), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 0 || fields[0] != fmt.Sprintf("%d:%d", device.Major, device.Minor) {
				continue
			}
			values := make(map[string]string)
			for _, field := range fields[1:] {
				pair := strings.SplitN(field, "=", 2)
				if len(pair) == 2 {
					values[pair[0]] = pair[1]
				}
			}
			for _, expected := range []struct {
				name  string
				value uint64
			}{
				{"rbps", device.RBPS}, {"wbps", device.WBPS}, {"riops", device.RIOPS}, {"wiops", device.WIOPS},
			} {
				if expected.value > 0 && values[expected.name] != strconv.FormatUint(expected.value, 10) {
					return fmt.Errorf("io.max %s read-back mismatch", expected.name)
				}
			}
			lineFound = true
			break
		}
		if !lineFound {
			return errors.New("io.max device read-back missing")
		}
	}
	return nil
}

func writeCgroupFile(dirFD int, name, value string) error {
	if !validCgroupComponent(name) {
		return ErrSystemdRuntimeCgroupProvisioning
	}
	fd, err := unix.Openat(dirFD, name, unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), name)
	_, writeErr := io.WriteString(file, value)
	closeErr := file.Close()
	return errors.Join(writeErr, closeErr)
}

func rollbackRuntimeRoot(serviceFD, runtimeFD int, runtimeName string, cause error) error {
	removeErr := removeRuntimeChildren(runtimeFD)
	if removeErr != nil {
		return errors.Join(cause, fmt.Errorf("%w: rollback child removal failed: %v", ErrCgroupProvisioningRollback, removeErr))
	}
	if err := verifyCgroupEmpty(runtimeFD); err != nil {
		return errors.Join(cause, fmt.Errorf("%w: rollback root is not empty: %v", ErrCgroupProvisioningRollback, err))
	}
	if err := unix.Unlinkat(serviceFD, runtimeName, unix.AT_REMOVEDIR); err != nil {
		return errors.Join(cause, fmt.Errorf("%w: rollback root removal failed: %v", ErrCgroupProvisioningRollback, err))
	}
	return cause
}

func killAndVerifyCgroupTree(runtimeFD int) error {
	return killAndVerifyCgroupTreeContext(context.Background(), runtimeFD)
}

func killAndVerifyCgroupTreeContext(ctx context.Context, runtimeFD int) error {
	if ctx == nil {
		return ErrSystemdRuntimeCgroupProvisioning
	}
	if err := verifyCgroupEmpty(runtimeFD); err == nil {
		return nil
	}
	killFD, err := unix.Openat(runtimeFD, "cgroup.kill", unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open generation cgroup.kill: %w", err)
	}
	file := os.NewFile(uintptr(killFD), "cgroup.kill")
	_, writeErr := file.WriteString("1")
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("terminate revoked runtime cgroup tree: %w", err)
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	var lastErr error
	for {
		if err := verifyCgroupEmpty(runtimeFD); err == nil {
			return nil
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), lastErr)
		case <-timer.C:
			return fmt.Errorf("runtime cgroup tree did not become empty after cgroup.kill: %w", lastErr)
		case <-ticker.C:
		}
	}
}

func removeRuntimeChildren(runtimeFD int) error {
	for _, child := range []string{"bootstrap", "payload-delegation"} {
		fd, err := openCgroupChild(runtimeFD, child)
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		if err != nil {
			return err
		}
		if child == "payload-delegation" {
			if err := removeEmptyChild(fd, "payload"); err != nil {
				_ = unix.Close(fd)
				return err
			}
		}
		if err := verifyCgroupEmpty(fd); err != nil {
			_ = unix.Close(fd)
			return err
		}
		_ = unix.Close(fd)
		if err := unix.Unlinkat(runtimeFD, child, unix.AT_REMOVEDIR); err != nil {
			return err
		}
	}
	return nil
}

func removeEmptyChild(parentFD int, child string) error {
	fd, err := openCgroupChild(parentFD, child)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := verifyCgroupEmpty(fd); err != nil {
		_ = unix.Close(fd)
		return err
	}
	_ = unix.Close(fd)
	return unix.Unlinkat(parentFD, child, unix.AT_REMOVEDIR)
}
