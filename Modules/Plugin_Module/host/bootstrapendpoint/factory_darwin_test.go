//go:build darwin

package bootstrapendpoint

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pride-plugin-module/host/runtimeattachment"
)

func TestDarwinFactoryCreatesPrivateAuthenticatedEndpoint(t *testing.T) {
	root := shortDarwinWorkspaceRoot(t)
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	factory, err := NewDarwinFactory(root)
	if err != nil {
		t.Fatalf("NewDarwinFactory() error = %v", err)
	}

	endpoint, err := factory.Create(context.Background(), darwinTestRequest(1))
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	descriptor := endpoint.Descriptor()
	if err := descriptor.Validate(); err != nil {
		t.Fatalf("Descriptor() invalid: %v", err)
	}
	workspaceInfo, err := os.Lstat(descriptor.WorkspaceLocator)
	if err != nil {
		t.Fatalf("stat workspace: %v", err)
	}
	if workspaceInfo.Mode().Perm() != 0700 || workspaceInfo.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("workspace mode = %v, want private 0700 directory", workspaceInfo.Mode())
	}
	socketInfo, err := os.Lstat(descriptor.EndpointLocator)
	if err != nil {
		t.Fatalf("stat socket: %v", err)
	}
	if socketInfo.Mode()&os.ModeSocket == 0 || socketInfo.Mode().Perm() != 0600 {
		t.Fatalf("socket mode = %v, want socket with mode 0600", socketInfo.Mode())
	}

	acceptedResult := make(chan PeerConnection, 1)
	acceptErr := make(chan error, 1)
	go func() {
		peer, err := endpoint.AcceptPeer(context.Background())
		if err != nil {
			acceptErr <- err
			return
		}
		acceptedResult <- peer
	}()

	client, err := net.Dial("unix", descriptor.EndpointLocator)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	defer client.Close()

	select {
	case peer := <-acceptedResult:
		defer peer.Conn.Close()
		if peer.Peer.PID != int64(os.Getpid()) {
			t.Fatalf("peer PID = %d, want %d", peer.Peer.PID, os.Getpid())
		}
		if peer.Peer.UID != uint32(os.Getuid()) {
			t.Fatalf("peer UID = %d, want %d", peer.Peer.UID, os.Getuid())
		}
	case err := <-acceptErr:
		t.Fatalf("AcceptPeer() error = %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("AcceptPeer() timed out")
	}

	if err := endpoint.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := endpoint.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	if _, err := os.Lstat(descriptor.EndpointLocator); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket still exists after Close(), stat error = %v", err)
	}
	if _, err := os.Lstat(descriptor.WorkspaceLocator); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("workspace still exists after Close(), stat error = %v", err)
	}
}

func TestDarwinFactoryRejectsInsecureWorkspaceRoot(t *testing.T) {
	root := shortDarwinWorkspaceRoot(t)
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := NewDarwinFactory(root); !errors.Is(err, ErrInvalidWorkspaceRoot) {
		t.Fatalf("NewDarwinFactory() error = %v, want ErrInvalidWorkspaceRoot", err)
	}
}

func TestDarwinFactoryRejectsExistingGenerationWorkspace(t *testing.T) {
	root := shortDarwinWorkspaceRoot(t)
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	factory, err := NewDarwinFactory(root)
	if err != nil {
		t.Fatal(err)
	}
	request := darwinTestRequest(3)
	first, err := factory.Create(context.Background(), request)
	if err != nil {
		t.Fatalf("first Create() error = %v", err)
	}
	defer first.Close()

	if _, err := factory.Create(context.Background(), request); !errors.Is(err, ErrWorkspaceUnavailable) {
		t.Fatalf("second Create() error = %v, want ErrWorkspaceUnavailable", err)
	}
	if _, err := os.Stat(first.Descriptor().EndpointLocator); err != nil {
		t.Fatalf("existing endpoint was disturbed: %v", err)
	}
}

func TestDarwinFactoryRejectsCanceledContext(t *testing.T) {
	root := shortDarwinWorkspaceRoot(t)
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	factory, err := NewDarwinFactory(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := factory.Create(ctx, darwinTestRequest(4)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Create() error = %v, want context.Canceled", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("workspace created for canceled request: %v", entries)
	}
}

func darwinTestRequest(generation int64) Request {
	return Request{
		Identity: runtimeattachment.RuntimeIdentity{
			InstanceID:     "darwin-factory-instance",
			PluginID:       "example.linux-factory",
			PluginVersion:  "1.0.0",
			ArtifactSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
		AttachmentGeneration: generation,
		Platform:             PlatformDarwin,
	}
}

func TestDarwinFactoryWorkspaceLocatorIsContained(t *testing.T) {
	root := shortDarwinWorkspaceRoot(t)
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	factory, err := NewDarwinFactory(root)
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := factory.Create(context.Background(), darwinTestRequest(5))
	if err != nil {
		t.Fatal(err)
	}
	defer endpoint.Close()
	relative, err := filepath.Rel(root, endpoint.Descriptor().WorkspaceLocator)
	if err != nil {
		t.Fatal(err)
	}
	if relative == "." || relative == ".." || filepath.IsAbs(relative) {
		t.Fatalf("workspace escaped root: %q", relative)
	}
}

func shortDarwinWorkspaceRoot(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("/private/tmp", "pbe-")
	if err != nil {
		t.Fatalf("MkdirTemp() error = %v", err)
	}
	if err := os.Chmod(root, 0700); err != nil {
		_ = os.RemoveAll(root)
		t.Fatalf("Chmod() error = %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	return root
}


func TestDarwinEndpointCloseClosesAcceptedStreams(t *testing.T) {
	root := shortDarwinWorkspaceRoot(t)
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	factory, err := NewDarwinFactory(root)
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := factory.Create(context.Background(), darwinTestRequest(99))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := net.Dial("unix", endpoint.Descriptor().EndpointLocator)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	accepted := make(chan PeerConnection, 1)
	acceptErr := make(chan error, 1)
	go func() {
		peer, err := endpoint.AcceptPeer(ctx)
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- peer
	}()

	var peer PeerConnection
	select {
	case peer = <-accepted:
	case err := <-acceptErr:
		t.Fatalf("AcceptPeer() error = %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := endpoint.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, err := peer.Conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("accepted stream remained open after endpoint Close")
	}
	if err := peer.Conn.Close(); err != nil {
		t.Fatalf("peer connection Close() error = %v", err)
	}
}
