//go:build windows

package bootstrapendpoint

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"pride-plugin-module/host/runtimeattachment"
	"pride-plugin-module/runtimeipc"
)

func TestWindowsFactoryCreatesPrivateAuthenticatedEndpoint(t *testing.T) {
	factory := NewWindowsFactory()
	endpoint, err := factory.Create(context.Background(), windowsTestRequest(1))
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	descriptor := endpoint.Descriptor()
	if err := descriptor.Validate(); err != nil {
		t.Fatalf("Descriptor() invalid: %v", err)
	}
	if descriptor.WorkspaceLocator == "" || descriptor.EndpointLocator == "" {
		t.Fatal("factory returned empty endpoint locators")
	}

	accepted := make(chan PeerConnection, 1)
	acceptErr := make(chan error, 1)
	go func() {
		peer, err := endpoint.AcceptPeer(context.Background())
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- peer
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := runtimeipc.DialWindowsPeer(ctx, descriptor.EndpointLocator, windows.GetCurrentProcessId())
	if err != nil {
		t.Fatalf("DialWindowsPeer() error = %v", err)
	}
	defer client.File.Close()

	select {
	case peer := <-accepted:
		if peer.Peer.PID != int64(os.Getpid()) {
			t.Fatalf("peer PID = %d, want %d", peer.Peer.PID, os.Getpid())
		}
		defer peer.Conn.Close()
		if _, err := client.File.Write([]byte("ping")); err != nil {
			t.Fatal(err)
		}
		buffer := make([]byte, 4)
		if _, err := peer.Conn.Read(buffer); err != nil {
			t.Fatal(err)
		}
		if string(buffer) != "ping" {
			t.Fatalf("unexpected pipe payload %q", buffer)
		}
	case err := <-acceptErr:
		t.Fatalf("AcceptPeer() error = %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if err := endpoint.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := endpoint.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
}

func TestWindowsFactoryRejectsInvalidRequestAndCanceledContext(t *testing.T) {
	factory := NewWindowsFactory()
	if _, err := factory.Create(context.Background(), Request{}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("Create(invalid) error = %v, want ErrInvalidRequest", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := factory.Create(ctx, windowsTestRequest(2)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Create(canceled) error = %v, want context.Canceled", err)
	}
}

func TestWindowsFactoryCloseClosesAcceptedConnections(t *testing.T) {
	endpoint, err := NewWindowsFactory().Create(context.Background(), windowsTestRequest(3))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := runtimeipc.DialWindowsPeer(ctx, endpoint.Descriptor().EndpointLocator, windows.GetCurrentProcessId())
	if err != nil {
		t.Fatal(err)
	}
	defer client.File.Close()

	accepted := make(chan PeerConnection, 1)
	go func() {
		peer, err := endpoint.AcceptPeer(ctx)
		if err == nil {
			accepted <- peer
		}
	}()
	var peer PeerConnection
	select {
	case peer = <-accepted:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := endpoint.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("accepted connection remained open after endpoint Close")
	}
}

func windowsTestRequest(generation int64) Request {
	return Request{
		Identity: runtimeattachment.RuntimeIdentity{
			InstanceID:     "windows-factory-instance",
			PluginID:       "example.windows-factory",
			PluginVersion:  "1.0.0",
			ArtifactSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
		AttachmentGeneration: generation,
		Platform:             PlatformWindows,
	}
}

var _ net.Conn = (*windowsPipeConn)(nil)
