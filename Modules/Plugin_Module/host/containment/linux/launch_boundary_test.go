//go:build linux

package linux

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func boundaryForTest(t *testing.T, directory string) *CgroupV2LaunchBoundary {
	t.Helper()
	file, err := os.Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Dup(int(file.Fd()))
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	return &CgroupV2LaunchBoundary{fd: fd}
}

func TestOpenCgroupV2LaunchBoundaryRejectsUntrustedPathsAndNonCgroupFS(t *testing.T) {
	directory := t.TempDir()
	if _, err := OpenCgroupV2LaunchBoundary(directory); !errorsIs(err, ErrInvalidCgroupLaunchBoundary) {
		t.Fatalf("non-cgroup filesystem error = %v, want ErrInvalidCgroupLaunchBoundary", err)
	}
	if _, err := OpenCgroupV2LaunchBoundary(filepath.Join(directory, "..", "escape")); !errorsIs(err, ErrInvalidCgroupLaunchBoundary) {
		t.Fatalf("unclean path error = %v, want ErrInvalidCgroupLaunchBoundary", err)
	}
	link := filepath.Join(directory, "link")
	if err := os.Symlink(directory, link); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenCgroupV2LaunchBoundary(filepath.Join(link, "child")); err == nil {
		t.Fatal("expected symlink path component to be rejected")
	}
}

func TestCgroupV2LaunchBoundaryConfiguresAtomicCgroupPlacement(t *testing.T) {
	boundary := boundaryForTest(t, t.TempDir())
	defer boundary.Close()

	command := exec.Command("true")
	if err := boundary.Configure(command); err != nil {
		t.Fatal(err)
	}
	if command.SysProcAttr == nil || !command.SysProcAttr.UseCgroupFD {
		t.Fatal("Configure() did not enable UseCgroupFD")
	}
	if command.SysProcAttr.CgroupFD != boundary.fd {
		t.Fatalf("CgroupFD = %d, want retained descriptor %d", command.SysProcAttr.CgroupFD, boundary.fd)
	}
	if !command.SysProcAttr.Setpgid {
		t.Fatal("Configure() did not preserve supplementary process-group setup")
	}
}

func TestCgroupV2LaunchBoundaryAttachRequiresObservedMembership(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "cgroup.procs"), []byte("12345\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	boundary := boundaryForTest(t, directory)
	defer boundary.Close()

	command := &exec.Cmd{Process: &os.Process{Pid: 12346}}
	if err := boundary.Attach(command); !errorsIs(err, ErrCgroupLaunchPlacement) {
		t.Fatalf("Attach() error = %v, want ErrCgroupLaunchPlacement", err)
	}
	command.Process.Pid = 12345
	if err := boundary.Attach(command); err != nil {
		t.Fatalf("Attach() for observed member error = %v", err)
	}
}

func TestCgroupV2LaunchBoundaryTerminateUsesOnlyCgroupKill(t *testing.T) {
	directory := t.TempDir()
	killPath := filepath.Join(directory, "cgroup.kill")
	if err := os.WriteFile(killPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	boundary := boundaryForTest(t, directory)
	if err := boundary.Terminate(); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(killPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "1" {
		t.Fatalf("cgroup.kill contents = %q, want %q", contents, "1")
	}
	if err := boundary.Close(); err != nil {
		t.Fatal(err)
	}
	if err := boundary.Close(); err != nil {
		t.Fatalf("idempotent Close() error = %v", err)
	}
	if err := boundary.Terminate(); err == nil {
		t.Fatal("Terminate() succeeded after boundary was closed")
	}
}

func TestCgroupV2LaunchBoundaryConfigureRejectsClosedHandle(t *testing.T) {
	boundary := boundaryForTest(t, t.TempDir())
	if err := boundary.Close(); err != nil {
		t.Fatal(err)
	}
	if err := boundary.Configure(exec.Command("true")); err == nil {
		t.Fatal("Configure() succeeded with a closed cgroup descriptor")
	}
}

func errorsIs(err, target error) bool {
	return err != nil && (err == target || strings.Contains(err.Error(), target.Error()))
}

var _ = syscall.SIGKILL
