//go:build linux

package linux

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"

	"pride-plugin-module/runtimeprocess"
)

var (
	ErrInvalidCgroupLaunchBoundary = errors.New("invalid Linux cgroup v2 launch boundary")
	ErrCgroupLaunchPlacement       = errors.New("Linux cgroup v2 launch placement could not be verified")
)

// CgroupV2LaunchBoundary holds a trusted cgroup v2 directory descriptor. The
// descriptor is used by clone3/CLONE_INTO_CGROUP before the worker executable
// begins and remains open until Supervisor.Forget releases process ownership.
type CgroupV2LaunchBoundary struct {
	mu sync.Mutex
	fd int
}

// OpenCgroupV2LaunchBoundary opens a cgroup v2 directory without following
// symlinks in any path component. The path must come from trusted Host state,
// never from Plugin metadata or a runtime start request.
func OpenCgroupV2LaunchBoundary(path string) (*CgroupV2LaunchBoundary, error) {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" || strings.ContainsRune(path, 0) {
		return nil, ErrInvalidCgroupLaunchBoundary
	}

	fd, err := openDirectoryNoFollow(path)
	if err != nil {
		return nil, fmt.Errorf("%w: open trusted cgroup directory: %v", ErrInvalidCgroupLaunchBoundary, err)
	}
	var statfs unix.Statfs_t
	if err := unix.Fstatfs(fd, &statfs); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("%w: inspect filesystem type: %v", ErrInvalidCgroupLaunchBoundary, err)
	}
	if uint64(statfs.Type) != uint64(unix.CGROUP2_SUPER_MAGIC) {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("%w: target is not on a cgroup v2 filesystem", ErrInvalidCgroupLaunchBoundary)
	}
	killFD, err := unix.Openat(fd, "cgroup.kill", unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("%w: cgroup.kill is unavailable or not writable: %v", ErrInvalidCgroupLaunchBoundary, err)
	}
	if err := unix.Close(killFD); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("%w: close cgroup.kill probe: %v", ErrInvalidCgroupLaunchBoundary, err)
	}
	return &CgroupV2LaunchBoundary{fd: fd}, nil
}

func openDirectoryNoFollow(path string) (int, error) {
	current, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	for _, component := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		next, openErr := unix.Openat(current, component, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		_ = unix.Close(current)
		if openErr != nil {
			return -1, openErr
		}
		current = next
	}
	return current, nil
}

// Configure requests kernel-atomic placement with CLONE_INTO_CGROUP. Go's
// exec implementation returns an error if this requested placement cannot be
// established; this method never degrades to post-start migration.
func (b *CgroupV2LaunchBoundary) Configure(command *exec.Cmd) error {
	if b == nil || command == nil {
		return ErrInvalidCgroupLaunchBoundary
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fd < 0 {
		return ErrInvalidCgroupLaunchBoundary
	}
	command.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:     true,
		UseCgroupFD: true,
		CgroupFD:    b.fd,
	}
	return nil
}

// Attach verifies that the newly created process is visible in the exact
// cgroup directory used for atomic creation. It performs no migration.
func (b *CgroupV2LaunchBoundary) Attach(command *exec.Cmd) error {
	if b == nil || command == nil || command.Process == nil || command.Process.Pid <= 0 {
		return runtimeprocess.ErrProcessNotRunning
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fd < 0 {
		return ErrInvalidCgroupLaunchBoundary
	}
	fileFD, err := unix.Openat(b.fd, "cgroup.procs", unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("%w: open cgroup.procs: %v", ErrCgroupLaunchPlacement, err)
	}
	file := os.NewFile(uintptr(fileFD), "cgroup.procs")
	contents, readErr := io.ReadAll(io.LimitReader(file, 1<<20))
	closeErr := file.Close()
	if readErr != nil || closeErr != nil {
		return fmt.Errorf("%w: read cgroup.procs: %v", ErrCgroupLaunchPlacement, errors.Join(readErr, closeErr))
	}
	for _, value := range strings.Fields(string(contents)) {
		if value == fmt.Sprintf("%d", command.Process.Pid) {
			return nil
		}
	}
	return fmt.Errorf("%w: launched PID is absent from target cgroup", ErrCgroupLaunchPlacement)
}

// Terminate uses the kernel cgroup.kill control file. It deliberately has no
// PID/process-group fallback because those mechanisms do not contain the
// worker's descendant process tree.
func (b *CgroupV2LaunchBoundary) Terminate() error {
	if b == nil {
		return ErrInvalidCgroupLaunchBoundary
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fd < 0 {
		return ErrInvalidCgroupLaunchBoundary
	}
	fileFD, err := unix.Openat(b.fd, "cgroup.kill", unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open cgroup.kill: %w", err)
	}
	file := os.NewFile(uintptr(fileFD), "cgroup.kill")
	_, writeErr := file.WriteString("1")
	closeErr := file.Close()
	return errors.Join(writeErr, closeErr)
}

// Close releases the retained directory descriptor. Supervisor calls this
// only when the Host explicitly releases the confirmed-exited process record.
func (b *CgroupV2LaunchBoundary) Close() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fd < 0 {
		return nil
	}
	err := unix.Close(b.fd)
	if err == nil {
		b.fd = -1
	}
	return err
}
