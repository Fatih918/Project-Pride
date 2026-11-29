//go:build windows

package runtimeprocess

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
)

func TestWindowsJobObjectTerminatesWorkerTree(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "worker.go")
	executable := filepath.Join(root, "worker.exe")
	sourceCode := `package main

import (
	"os"
	"os/exec"
	"strconv"
	"time"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "child" {
		for { time.Sleep(time.Hour) }
	}
	endpoint := os.Getenv("PRIDE_RUNTIME_IPC_ENDPOINT")
	child := exec.Command(os.Args[0], "child")
	if err := child.Start(); err != nil {
		os.Exit(2)
	}
	_ = os.WriteFile(endpoint+".childpid", []byte(strconv.Itoa(child.Process.Pid)), 0600)
	for { time.Sleep(time.Hour) }
}
`
	if err := os.WriteFile(source, []byte(sourceCode), 0600); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", executable, source)
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build worker fixture: %v: %s", err, output)
	}

	workingDirectory := filepath.Join(root, "work")
	if err := os.Mkdir(workingDirectory, 0700); err != nil {
		t.Fatal(err)
	}
	executableBytes, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(executableBytes)
	request := LaunchRequest{
		OperationID: "windows-job-tree",
		Identity: lifecycle.RuntimeIdentity{
			InstanceID: "windows-job-instance",
			Artifact: lifecycle.RuntimeArtifact{
				PluginID:      domain.PluginID("example.worker"),
				PluginVersion: "1.0.0",
				SHA256:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
		},
		ExecutablePath:   executable,
		ExecutableSHA256: hex.EncodeToString(digest[:]),
		WorkingDirectory: workingDirectory,
		IPCEndpoint:      filepath.Join(root, "worker-endpoint"),
	}

	supervisor := NewSupervisor()
	process, err := supervisor.Launch(context.Background(), request)
	if err != nil {
		t.Fatalf("Launch() error = %v", err)
	}

	childPIDPath := request.IPCEndpoint + ".childpid"
	var childPID uint32
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		data, readErr := os.ReadFile(childPIDPath)
		if readErr == nil {
			value, parseErr := strconv.ParseUint(string(data), 10, 32)
			if parseErr != nil {
				t.Fatalf("parse child PID: %v", parseErr)
			}
			childPID = uint32(value)
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if childPID == 0 {
		_ = supervisor.Terminate(context.Background(), request.Identity)
		t.Fatal("worker did not report its child process")
	}

	if err := supervisor.Terminate(context.Background(), request.Identity); err != nil {
		t.Fatalf("Terminate() error = %v", err)
	}
	if _, ok := process.WaitError(); !ok {
		t.Fatal("worker process was not reaped")
	}

	child, err := windows.OpenProcess(windows.SYNCHRONIZE, false, childPID)
	if err != nil {
		t.Fatalf("open child process after Job Object termination: %v", err)
	}
	defer windows.CloseHandle(child)
	wait, err := windows.WaitForSingleObject(child, 5_000)
	if err != nil {
		t.Fatalf("wait for child process: %v", err)
	}
	if wait != windows.WAIT_OBJECT_0 {
		t.Fatalf("child process was not terminated by Job Object (wait=%d)", wait)
	}
	if err := supervisor.Forget(request.Identity); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsJobObjectBoundaryClosesIdempotently(t *testing.T) {
	boundary := &windowsJobBoundary{}
	if err := boundary.Close(); err != nil {
		t.Fatalf("Close() on empty boundary: %v", err)
	}
	if err := boundary.Terminate(); err != ErrProcessNotRunning {
		t.Fatalf("Terminate() on empty boundary = %v, want %v", err, ErrProcessNotRunning)
	}
	if got := fmt.Sprint(boundary); got == "" {
		t.Fatal("unexpected empty boundary representation")
	}
}
