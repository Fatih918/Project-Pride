//go:build linux || darwin

package runtimeprocess

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
)

func testLaunchRequest(t *testing.T, executable string, operationID, instanceID string) LaunchRequest {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatal(err)
	}
	executable = resolved

	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	return LaunchRequest{
		OperationID: operationID,
		Identity: lifecycle.RuntimeIdentity{
			InstanceID: instanceID,
			Artifact: lifecycle.RuntimeArtifact{
				PluginID:      domain.PluginID("example.worker"),
				PluginVersion: "1.0.0",
				SHA256:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
		},
		ExecutablePath:   executable,
		ExecutableSHA256: hex.EncodeToString(digest[:]),
		WorkingDirectory: t.TempDir(),
		IPCEndpoint:      filepath.Join(t.TempDir(), "worker.sock"),
	}
}

type recordingLaunchBoundary struct {
	mu             sync.Mutex
	closed         int
	attached       bool
	configureErr   error
	attachErr      error
	terminateCalls int
}

func (b *recordingLaunchBoundary) Configure(command *exec.Cmd) error {
	if b.configureErr != nil {
		return b.configureErr
	}
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

func (b *recordingLaunchBoundary) Attach(command *exec.Cmd) error {
	if command == nil || command.Process == nil {
		return ErrProcessNotRunning
	}
	b.mu.Lock()
	b.attached = true
	b.mu.Unlock()
	return b.attachErr
}

func (b *recordingLaunchBoundary) Terminate() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.terminateCalls++
	return nil
}

func (b *recordingLaunchBoundary) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed++
	return nil
}

func (b *recordingLaunchBoundary) state() (bool, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.attached, b.closed
}

func TestSupervisorLaunchWithBoundaryRetainsBoundaryUntilForget(t *testing.T) {
	executable, err := exec.LookPath("true")
	if err != nil {
		t.Skipf("true executable unavailable: %v", err)
	}
	supervisor := NewSupervisor()
	request := testLaunchRequest(t, executable, "operation-boundary", "instance-boundary")
	boundary := &recordingLaunchBoundary{}
	process, err := supervisor.LaunchWithBoundary(context.Background(), request, boundary)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-process.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("worker process did not exit")
	}
	attached, closed := boundary.state()
	if !attached {
		t.Fatal("launch boundary Attach() was not called")
	}
	if closed != 0 {
		t.Fatalf("boundary Close() calls before Forget = %d, want 0", closed)
	}
	if err := supervisor.Forget(request.Identity); err != nil {
		t.Fatal(err)
	}
	_, closed = boundary.state()
	if closed != 1 {
		t.Fatalf("boundary Close() calls after Forget = %d, want 1", closed)
	}
}

func TestSupervisorLaunchWithBoundaryClosesBoundaryWhenConfigureFails(t *testing.T) {
	executable, err := exec.LookPath("true")
	if err != nil {
		t.Skipf("true executable unavailable: %v", err)
	}
	configureErr := errors.New("containment placement unavailable")
	boundary := &recordingLaunchBoundary{configureErr: configureErr}
	supervisor := NewSupervisor()
	request := testLaunchRequest(t, executable, "operation-boundary-config-failure", "instance-boundary-config-failure")
	if _, err := supervisor.LaunchWithBoundary(context.Background(), request, boundary); !errors.Is(err, configureErr) {
		t.Fatalf("LaunchWithBoundary() error = %v, want configure error", err)
	}
	attached, closed := boundary.state()
	if attached {
		t.Fatal("Attach() called after Configure() failed")
	}
	if closed != 1 {
		t.Fatalf("boundary Close() calls = %d, want 1", closed)
	}
}

func TestSupervisorLaunchWithBoundaryRejectsNilBoundary(t *testing.T) {
	supervisor := NewSupervisor()
	if _, err := supervisor.LaunchWithBoundary(context.Background(), LaunchRequest{}, nil); err != ErrInvalidLaunchRequest {
		t.Fatalf("LaunchWithBoundary() error = %v, want ErrInvalidLaunchRequest", err)
	}
}

func TestRingBufferRetainsNewestBytesAndCountsTruncation(t *testing.T) {
	buffer := newRingBuffer(4)
	if n, err := buffer.Write([]byte("abcdef")); err != nil || n != 6 {
		t.Fatalf("Write() = (%d, %v)", n, err)
	}
	got := buffer.Snapshot()
	if string(got.Data) != "cdef" || got.Truncated != 2 {
		t.Fatalf("snapshot = %q truncated=%d", got.Data, got.Truncated)
	}
}

func TestSupervisorLaunchIsIdempotentAndReapsProcess(t *testing.T) {
	executable, err := exec.LookPath("true")
	if err != nil {
		t.Skipf("true executable unavailable: %v", err)
	}
	supervisor := NewSupervisor()
	request := testLaunchRequest(t, executable, "operation-true", "instance-true")
	process, err := supervisor.Launch(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := supervisor.Launch(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if replayed != process {
		t.Fatal("idempotent launch did not return the existing process")
	}
	select {
	case <-process.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("worker process did not exit")
	}
	if err, ok := process.WaitError(); !ok || err != nil {
		t.Fatalf("worker exit result = (%v, %v)", err, ok)
	}
	if err := supervisor.Forget(request.Identity); err != nil {
		t.Fatal(err)
	}
}

func TestSupervisorRejectsOperationIDReuseAndExecutableTampering(t *testing.T) {
	// This test must terminate a live process. A fast-exiting executable such
	// as "true" can exit before Terminate signals its process group, making
	// the test race with the supervisor's Wait goroutine on macOS.
	executable, err := exec.LookPath("yes")
	if err != nil {
		t.Skipf("yes executable unavailable: %v", err)
	}
	supervisor := NewSupervisor()
	request := testLaunchRequest(t, executable, "operation-conflict", "instance-one")
	other := request
	other.Identity.InstanceID = "instance-two"
	process, err := supervisor.Launch(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := supervisor.Launch(context.Background(), other); err != ErrOperationConflict {
		t.Fatalf("operation reuse error = %v, want ErrOperationConflict", err)
	}

	// Wait until the worker is demonstrably running before testing group
	// termination, rather than racing process startup or immediate exit.
	deadline := time.Now().Add(3 * time.Second)
	for len(process.Stdout().Data) == 0 && time.Now().Before(deadline) {
		select {
		case <-process.Done():
			t.Fatal("worker exited before termination test")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	if len(process.Stdout().Data) == 0 {
		t.Fatal("worker did not produce output before termination")
	}
	if err := supervisor.Terminate(context.Background(), request.Identity); err != nil {
		t.Fatal(err)
	}
	if _, ok := process.WaitError(); !ok {
		t.Fatal("process was not reaped after termination")
	}
	if err := supervisor.Forget(request.Identity); err != nil {
		t.Fatal(err)
	}

	request = testLaunchRequest(t, executable, "operation-tamper", "instance-tamper")
	request.ExecutableSHA256 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if _, err := supervisor.Launch(context.Background(), request); err != ErrInvalidLaunchRequest {
		t.Fatalf("tampered executable error = %v, want ErrInvalidLaunchRequest", err)
	}
}

func TestSupervisorTerminatesOwnedProcessGroupAndBoundsOutput(t *testing.T) {
	executable, err := exec.LookPath("yes")
	if err != nil {
		t.Skipf("yes executable unavailable: %v", err)
	}
	supervisor := NewSupervisor()
	request := testLaunchRequest(t, executable, "operation-yes", "instance-yes")
	process, err := supervisor.Launch(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for process.Stdout().Truncated == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := supervisor.Terminate(context.Background(), request.Identity); err != nil {
		t.Fatal(err)
	}
	if _, ok := process.WaitError(); !ok {
		t.Fatal("process was not reaped after termination")
	}
	output := process.Stdout()
	if len(output.Data) > MaxCapturedOutputBytes || output.Truncated == 0 {
		t.Fatalf("stdout was not bounded: bytes=%d truncated=%d", len(output.Data), output.Truncated)
	}
	if err := supervisor.Forget(request.Identity); err != nil {
		t.Fatal(err)
	}
}

func TestSupervisorTerminatesCgroupWhenPostStartAttachmentVerificationFails(t *testing.T) {
	executable, err := exec.LookPath("true")
	if err != nil {
		t.Skipf("true executable unavailable: %v", err)
	}
	attachErr := errors.New("post-start cgroup membership verification failed")
	boundary := &recordingLaunchBoundary{attachErr: attachErr}
	supervisor := NewSupervisor()
	request := testLaunchRequest(t, executable, "operation-boundary-attach-failure", "instance-boundary-attach-failure")
	if _, err := supervisor.LaunchWithBoundary(context.Background(), request, boundary); !errors.Is(err, attachErr) {
		t.Fatalf("LaunchWithBoundary() error = %v, want attach error", err)
	}
	attached, closed := boundary.state()
	if !attached || closed != 1 || boundary.terminateCalls != 1 {
		t.Fatalf("boundary state attached=%v closed=%d terminate calls=%d, want true/1/1",
			attached, closed, boundary.terminateCalls)
	}
	if _, exists := supervisor.processes[request.Identity]; exists {
		t.Fatal("failed attachment process was registered as owned")
	}
}
