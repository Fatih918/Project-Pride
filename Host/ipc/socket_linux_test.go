//go:build linux

package ipc

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func socketFixture(t *testing.T) (UnixSocketConfig, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0750); err != nil { t.Fatal(err) }
	stat, ok := os.Stat(dir)
	if !ok { t.Fatal("temporary directory stat unavailable") }
	sys, ok := stat.Sys().(interface{ Getuid() uint32 })
	_ = sys
	_ = ok
	// The test process owns this directory; its effective group is used for
	// both the directory and socket so the test does not require root.
	cfg := UnixSocketConfig{
		Path: filepath.Join(dir, "credential-key.sock"),
		OwnerUID: uint32(os.Getuid()),
		GroupGID: uint32(os.Getgid()),
	}
	return cfg, dir
}

func TestListenCredentialSocketCreatesRestrictedLocalSocket(t *testing.T) {
	cfg, _ := socketFixture(t)
	listener, err := ListenCredentialSocket(cfg)
	if err != nil { t.Fatal(err) }
	defer listener.Close()

	info, err := os.Lstat(cfg.Path)
	if err != nil { t.Fatal(err) }
	if info.Mode()&os.ModeSocket == 0 { t.Fatalf("path is not a socket: %v", info.Mode()) }
	if info.Mode().Perm() != 0660 { t.Fatalf("socket mode=%o, want 660", info.Mode().Perm()) }
	stat := info.Sys().(*syscall.Stat_t)
	if stat.Uid != cfg.OwnerUID || stat.Gid != cfg.GroupGID {
		t.Fatalf("socket owner=%d:%d, want %d:%d", stat.Uid, stat.Gid, cfg.OwnerUID, cfg.GroupGID)
	}

	client, err := net.Dial("unix", cfg.Path)
	if err != nil { t.Fatal(err) }
	defer client.Close()
	server, err := listener.Accept()
	if err != nil { t.Fatal(err) }
	_ = server.Close()
}

func TestListenCredentialSocketRefusesExistingPath(t *testing.T) {
	cfg, _ := socketFixture(t)
	if err := os.WriteFile(cfg.Path, []byte("do not replace"), 0600); err != nil { t.Fatal(err) }
	if _, err := ListenCredentialSocket(cfg); !errors.Is(err, ErrSocketPathExists) {
		t.Fatalf("expected ErrSocketPathExists, got %v", err)
	}
	data, err := os.ReadFile(cfg.Path)
	if err != nil { t.Fatal(err) }
	if string(data) != "do not replace" { t.Fatal("existing path was modified") }
}

func TestListenCredentialSocketRejectsInsecureDirectory(t *testing.T) {
	cfg, dir := socketFixture(t)
	if err := os.Chmod(dir, 0770); err != nil { t.Fatal(err) }
	if _, err := ListenCredentialSocket(cfg); !errors.Is(err, ErrInsecureSocketDirectory) {
		t.Fatalf("expected insecure directory rejection, got %v", err)
	}
}

func TestListenCredentialSocketRejectsSymlinkDirectory(t *testing.T) {
	cfg, dir := socketFixture(t)
	alias := dir + "-alias"
	if err := os.Symlink(dir, alias); err != nil { t.Fatal(err) }
	cfg.Path = filepath.Join(alias, "credential-key.sock")
	if _, err := ListenCredentialSocket(cfg); !errors.Is(err, ErrInsecureSocketDirectory) {
		t.Fatalf("expected symlink directory rejection, got %v", err)
	}
}

func TestCloseDoesNotRemoveReplacedSocketPath(t *testing.T) {
	cfg, _ := socketFixture(t)
	listener, err := ListenCredentialSocket(cfg)
	if err != nil { t.Fatal(err) }
	if err := os.Remove(cfg.Path); err != nil { t.Fatal(err) }
	const replacement = "replacement owned by another actor"
	if err := os.WriteFile(cfg.Path, []byte(replacement), 0600); err != nil { t.Fatal(err) }
	if err := listener.Close(); err != nil { t.Fatal(err) }
	data, err := os.ReadFile(cfg.Path)
	if err != nil { t.Fatal(err) }
	if string(data) != replacement { t.Fatal("listener removed or modified replacement path") }
}

func TestListenCredentialSocketRejectsInvalidPath(t *testing.T) {
	cfg, _ := socketFixture(t)
	cfg.Path = "relative.sock"
	if _, err := ListenCredentialSocket(cfg); !errors.Is(err, ErrInvalidSocketConfig) {
		t.Fatalf("expected invalid config rejection, got %v", err)
	}
}
