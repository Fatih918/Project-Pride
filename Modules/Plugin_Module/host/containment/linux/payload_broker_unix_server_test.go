//go:build linux

package linux

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPayloadBrokerUnixListenerAppliesAndVerifiesSocketPolicy(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "broker.sock")
	broker, err := NewPayloadDelegationBroker(&payloadBrokerResolverStub{}, &payloadBrokerOperationsStub{})
	if err != nil {
		t.Fatal(err)
	}
	server, err := ListenPayloadBrokerUnix(PayloadBrokerSocketConfig{
		Path: path, OwnerUID: uint32(os.Getuid()), PeerGID: uint32(os.Getgid()), SocketMode: 0660,
	}, broker)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0660 {
		t.Fatalf("socket metadata = mode %v, want socket 0660", info.Mode())
	}
}

func TestPayloadBrokerUnixListenerRejectsUnsafeParentAndExistingPath(t *testing.T) {
	broker, err := NewPayloadDelegationBroker(&payloadBrokerResolverStub{}, &payloadBrokerOperationsStub{})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	unsafe := filepath.Join(dir, "unsafe")
	if err := os.Mkdir(unsafe, 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unsafe, 0777); err != nil {
		t.Fatal(err)
	}
	if _, err := ListenPayloadBrokerUnix(PayloadBrokerSocketConfig{
		Path: filepath.Join(unsafe, "broker.sock"), OwnerUID: uint32(os.Getuid()), PeerGID: uint32(os.Getgid()),
	}, broker); !errors.Is(err, ErrPayloadBrokerSocket) {
		t.Fatalf("unsafe parent error = %v", err)
	}
	existing := filepath.Join(dir, "existing.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: existing, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if _, err := ListenPayloadBrokerUnix(PayloadBrokerSocketConfig{
		Path: existing, OwnerUID: uint32(os.Getuid()), PeerGID: uint32(os.Getgid()),
	}, broker); !errors.Is(err, ErrPayloadBrokerSocket) {
		t.Fatalf("existing path error = %v", err)
	}
}

func TestPayloadBrokerUnixServerCloseDoesNotRemoveReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "broker.sock")
	broker, err := NewPayloadDelegationBroker(&payloadBrokerResolverStub{}, &payloadBrokerOperationsStub{})
	if err != nil {
		t.Fatal(err)
	}
	server, err := ListenPayloadBrokerUnix(PayloadBrokerSocketConfig{
		Path: path, OwnerUID: uint32(os.Getuid()), PeerGID: uint32(os.Getgid()),
	}, broker)
	if err != nil {
		t.Fatal(err)
	}
	if err := server.listener.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	replacement, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	if err := server.Close(); !errors.Is(err, ErrPayloadBrokerSocket) {
		t.Fatalf("Close() error = %v, want replacement protection", err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("replacement socket was removed: %v", err)
	}
}

func TestPayloadBrokerUnixServerServeStopsOnContextCancellation(t *testing.T) {
	dir := t.TempDir()
	broker, err := NewPayloadDelegationBroker(&payloadBrokerResolverStub{}, &payloadBrokerOperationsStub{})
	if err != nil {
		t.Fatal(err)
	}
	server, err := ListenPayloadBrokerUnix(PayloadBrokerSocketConfig{
		Path: filepath.Join(dir, "broker.sock"), OwnerUID: uint32(os.Getuid()), PeerGID: uint32(os.Getgid()),
	}, broker)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Serve() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve() did not observe cancellation")
	}
}
