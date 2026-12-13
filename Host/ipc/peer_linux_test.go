//go:build linux

package ipc

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCaptureUnixPeerReturnsKernelBoundProcessEvidence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "peer.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name:path, Net:"unix"})
	if err != nil { t.Fatal(err) }
	defer listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	accepted := make(chan *net.UnixConn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := listener.AcceptUnix()
		if err != nil { acceptErr <- err; return }
		accepted <- conn
	}()
	clientRaw, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil { t.Fatal(err) }
	client := clientRaw.(*net.UnixConn)
	defer client.Close()

	select {
	case server := <-accepted:
		defer server.Close()
		evidence, err := CaptureUnixPeer(server)
		if err != nil { t.Fatal(err) }
		if evidence.PID != os.Getpid() || evidence.UID != uint32(os.Geteuid()) || evidence.GID != uint32(os.Getegid()) {
			t.Fatalf("unexpected peer IDs: %+v", evidence)
		}
		if evidence.ProcessGeneration == "" || evidence.BootID == "" || evidence.ExecutableSHA256 == "" || evidence.ExecutableIdentity == "" {
			t.Fatalf("incomplete process evidence: %+v", evidence)
		}
		if !filepath.IsAbs(evidence.CgroupPath) { t.Fatalf("cgroup path is not absolute: %q", evidence.CgroupPath) }
	case err := <-acceptErr:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestReadUnifiedCgroupRejectsMalformedAndMissingHierarchy(t *testing.T) {
	for _, input := range []string{
		"1:name=systemd:/system.slice/test.service\n",
		"0::relative/path\n",
		"0::/valid\n0::/duplicate\n",
		"malformed\n",
	} {
		root := t.TempDir()
		pidDir := filepath.Join(root, "123")
		if err := os.Mkdir(pidDir, 0700); err != nil { t.Fatal(err) }
		if err := os.WriteFile(filepath.Join(pidDir, "cgroup"), []byte(input), 0600); err != nil { t.Fatal(err) }
		if _, err := readUnifiedCgroup(root, 123); !errors.Is(err, ErrPeerEvidence) {
			t.Fatalf("input %q: expected ErrPeerEvidence, got %v", input, err)
		}
	}
}

func TestReadEffectiveIDsUsesEffectiveColumns(t *testing.T) {
	root := t.TempDir()
	pid := 99
	pidDir := filepath.Join(root, strconv.Itoa(pid))
	if err := os.Mkdir(pidDir, 0700); err != nil { t.Fatal(err) }
	status := "Name:\ttest\nUid:\t1000\t2000\t3000\t4000\nGid:\t10\t20\t30\t40\n"
	if err := os.WriteFile(filepath.Join(pidDir, "status"), []byte(status), 0600); err != nil { t.Fatal(err) }
	uid, gid, err := readEffectiveIDs(root, pid)
	if err != nil { t.Fatal(err) }
	if uid != 2000 || gid != 20 { t.Fatalf("got uid=%d gid=%d", uid, gid) }
}

func TestReadUnifiedCgroupAcceptsUnifiedHierarchy(t *testing.T) {
	root := t.TempDir()
	pidDir := filepath.Join(root, "77")
	if err := os.Mkdir(pidDir, 0700); err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(pidDir, "cgroup"), []byte("0::/system.slice/pride-ai.service\n"), 0600); err != nil { t.Fatal(err) }
	got, err := readUnifiedCgroup(root, 77)
	if err != nil { t.Fatal(err) }
	if got != "/system.slice/pride-ai.service" { t.Fatalf("unexpected cgroup: %q", got) }
	if strings.Contains(got, "..") { t.Fatalf("unexpected traversal: %q", got) }
}
