//go:build linux

package credentialtransport

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"pride-host/identity"
	"pride-host/ipc"
)

const processPeerHelperEnv = "PRIDE_TEST_CREDENTIAL_PEER_HELPER"
const processPeerSocketEnv = "PRIDE_TEST_CREDENTIAL_PEER_SOCKET"

// TestCredentialPeerProcessHelper is re-executed as a separate OS process by
// TestCredentialPeerRegistrationUsesKernelEvidence. It deliberately makes no
// identity claims: the parent derives identity exclusively from SO_PEERCRED
// and /proc evidence captured from the accepted Unix connection.
func TestCredentialPeerProcessHelper(t *testing.T) {
	if os.Getenv(processPeerHelperEnv) != "1" {
		return
	}
	conn, err := net.Dial("unix", os.Getenv(processPeerSocketEnv))
	if err != nil {
		t.Fatalf("helper dial Host socket: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("ready")); err != nil {
		t.Fatalf("helper signal readiness: %v", err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil {
		t.Fatalf("helper receive acknowledgement: %v", err)
	}
	if string(reply) != "ok" {
		t.Fatalf("unexpected Host acknowledgement %q", reply)
	}
}

func TestCredentialPeerRegistrationUsesKernelEvidence(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o710); err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	dirStat, ok := dirInfo.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("temporary directory does not expose Linux ownership metadata")
	}
	socketPath := filepath.Join(dir, "peer.sock")
	listener, err := ipc.ListenCredentialSocket(ipc.UnixSocketConfig{
		Path: socketPath, OwnerUID: dirStat.Uid, GroupGID: dirStat.Gid,
	})
	if err != nil {
		t.Fatalf("listen on restricted Host socket: %v", err)
	}
	defer listener.Close()

	cmd := exec.Command(os.Args[0], "-test.run=^TestCredentialPeerProcessHelper$")
	cmd.Env = append(os.Environ(),
		processPeerHelperEnv+"=1",
		processPeerSocketEnv+"="+socketPath,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start independent workload process: %v", err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}()

	conn, err := listener.Accept()
	if err != nil {
		t.Fatalf("accept independent workload process: %v", err)
	}
	defer conn.Close()
	ready := make([]byte, 5)
	if _, err := io.ReadFull(conn, ready); err != nil {
		t.Fatalf("read workload readiness signal: %v", err)
	}
	if string(ready) != "ready" {
		t.Fatalf("unexpected workload readiness signal %q", ready)
	}
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		t.Fatal("accepted connection is not a Unix socket")
	}

	// The helper must be a distinct process. This guards against accidentally
	// turning the acceptance test back into same-process peer capture.
	if cmd.Process.Pid == os.Getpid() {
		t.Fatal("workload helper unexpectedly shares the Host test process")
	}
	evidence, err := ipc.CaptureUnixPeer(unixConn)
	if err != nil {
		t.Fatalf("capture kernel-authenticated workload evidence: %v", err)
	}
	if evidence.PID != cmd.Process.Pid {
		t.Fatalf("captured peer PID=%d, launched workload PID=%d", evidence.PID, cmd.Process.Pid)
	}
	if evidence.CgroupPath == "/" {
		t.Skip("runner places the helper in the root cgroup; registry correctly rejects this identity")
	}
	if evidence.ProcessGeneration == "" || evidence.ExecutableIdentity == "" || evidence.ExecutableSHA256 == "" || evidence.BootID == "" {
		t.Fatalf("captured peer evidence is incomplete: %+v", evidence)
	}

	registry := identity.NewRegistry()
	registrationID, err := identity.NewRegistrationID()
	if err != nil {
		t.Fatal(err)
	}
	registration := identity.Registration{
		ID: registrationID,
		InstallationID: "process-test-installation",
		WorkloadID: "ai-module",
		PID: evidence.PID,
		UID: evidence.UID,
		GID: evidence.GID,
		BootID: evidence.BootID,
		ProcessGeneration: evidence.ProcessGeneration,
		ExecutableIdentity: evidence.ExecutableIdentity,
		ExecutableSHA256: evidence.ExecutableSHA256,
		CgroupPath: evidence.CgroupPath,
	}
	if err := registry.Register(registration); err != nil {
		t.Fatalf("trusted launcher register captured process evidence: %v", err)
	}

	if _, err := conn.Write([]byte("ok")); err != nil {
		t.Fatalf("acknowledge helper: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait for workload helper PID %s: %w", fmt.Sprint(cmd.Process.Pid), err)
	}
	if err := registry.Revoke(registrationID); err != nil {
		t.Fatalf("revoke process registration: %v", err)
	}
	if _, err := registry.Resolve(evidence); err == nil {
		t.Fatal("revoked workload process evidence still resolves")
	}
}
