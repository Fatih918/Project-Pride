//go:build darwin

package runtimeipc

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUnixPeerTransportAuthenticatesBothDirections(t *testing.T) {
	directory := shortUnixPeerTempDir(t)
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(directory, "worker.sock")
	listener, err := ListenUnixPeer(socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	accepted := make(chan *UnixPeerConn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		connection, err := listener.Accept(ctx, os.Getpid())
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- connection
	}()

	client, err := DialUnixPeer(ctx, socketPath, os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Conn.Close()
	if client.Peer.PID != os.Getpid() || client.Peer.UID != uint32(os.Getuid()) {
		t.Fatalf("unexpected server credentials: %+v", client.Peer)
	}
	select {
	case server := <-accepted:
		defer server.Conn.Close()
		if server.Peer.PID != os.Getpid() || server.Peer.UID != uint32(os.Getuid()) {
			t.Fatalf("unexpected client credentials: %+v", server.Peer)
		}
	case err := <-acceptErr:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestUnixPeerTransportRejectsUnexpectedPID(t *testing.T) {
	directory := shortUnixPeerTempDir(t)
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "worker.sock")
	listener, err := ListenUnixPeer(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := listener.Accept(ctx, os.Getpid()+1)
		result <- err
	}()
	client, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
	err = <-result
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected listener to keep waiting after rejecting peer, got %v", err)
	}
}

func TestUnixPeerListenerAcceptsRepeatedConnections(t *testing.T) {
	directory := shortUnixPeerTempDir(t)
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "worker.sock")
	listener, err := ListenUnixPeer(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	for attempt := 0; attempt < 2; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		accepted := make(chan *UnixPeerConn, 1)
		acceptErr := make(chan error, 1)
		go func() {
			connection, err := listener.Accept(ctx, os.Getpid())
			if err != nil {
				acceptErr <- err
				return
			}
			accepted <- connection
		}()
		client, err := DialUnixPeer(ctx, path, os.Getpid())
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		select {
		case server := <-accepted:
			_ = server.Conn.Close()
		case err := <-acceptErr:
			_ = client.Conn.Close()
			cancel()
			t.Fatal(err)
		case <-ctx.Done():
			_ = client.Conn.Close()
			cancel()
			t.Fatal(ctx.Err())
		}
		_ = client.Conn.Close()
		cancel()
	}
}

func TestUnixPeerListenerRejectsPeerWithoutConsumingEndpoint(t *testing.T) {
	directory := shortUnixPeerTempDir(t)
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "worker.sock")
	listener, err := ListenUnixPeer(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	badCtx, cancelBad := context.WithTimeout(context.Background(), 250*time.Millisecond)
	badResult := make(chan error, 1)
	go func() {
		_, err := listener.Accept(badCtx, os.Getpid()+1)
		badResult <- err
	}()
	badClient, err := (&net.Dialer{}).DialContext(badCtx, "unix", path)
	if err != nil {
		cancelBad()
		t.Fatal(err)
	}
	_ = badClient.Close()
	// Wait for Accept itself to return before starting the next Accept call.
	// Observing ctx.Done() alone is insufficient: the listener goroutine may
	// still hold acceptMu while unwinding its deadline-driven AcceptUnix call.
	select {
	case err := <-badResult:
		if !errors.Is(err, context.DeadlineExceeded) {
			cancelBad()
			t.Fatalf("expected rejected peer to leave listener waiting, got %v", err)
		}
	case <-time.After(2 * time.Second):
		cancelBad()
		t.Fatal("listener Accept did not return after its context deadline")
	}
	cancelBad()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	accepted := make(chan *UnixPeerConn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		connection, err := listener.Accept(ctx, os.Getpid())
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- connection
	}()
	client, err := DialUnixPeer(ctx, path, os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Conn.Close()
	select {
	case server := <-accepted:
		_ = server.Conn.Close()
	case err := <-acceptErr:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestUnixPeerListenerCloseUnblocksAccept(t *testing.T) {
	directory := shortUnixPeerTempDir(t)
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := ListenUnixPeer(filepath.Join(directory, "worker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := listener.Accept(context.Background(), os.Getpid())
		result <- err
	}()
	time.Sleep(50 * time.Millisecond)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("Accept() unexpectedly succeeded after listener close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close() did not unblock Accept()")
	}
}

func TestListenUnixPeerRejectsInsecureDirectory(t *testing.T) {
	parent := shortUnixPeerTempDir(t)
	directory := filepath.Join(parent, "shared")
	if err := os.Mkdir(directory, 0755); err != nil {
		t.Fatal(err)
	}
	_, err := ListenUnixPeer(filepath.Join(directory, "worker.sock"))
	if !errors.Is(err, ErrPeerAuthentication) {
		t.Fatalf("expected authentication error, got %v", err)
	}
}

func TestListenUnixPeerRejectsExistingPath(t *testing.T) {
	directory := shortUnixPeerTempDir(t)
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "worker.sock")
	if err := os.WriteFile(path, []byte("not a socket"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := ListenUnixPeer(path)
	if !errors.Is(err, ErrPeerAuthentication) {
		t.Fatalf("expected authentication error, got %v", err)
	}
}

func shortUnixPeerTempDir(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp("/private/tmp", "pride-")
	if err != nil {
		t.Fatalf("create short macOS temp directory: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Errorf("remove temp directory: %v", err)
		}
	})
	return directory
}

func TestUnixPeerListenerAcceptPeerReturnsKernelIdentity(t *testing.T) {
	directory := shortUnixPeerTempDir(t)
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "peer.sock")
	listener, err := ListenUnixPeer(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	accepted := make(chan *UnixPeerConn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := listener.AcceptPeer(ctx)
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- conn
	}()

	client, err := DialUnixPeer(ctx, path, os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Conn.Close()

	select {
	case peer := <-accepted:
		defer peer.Conn.Close()
		if peer.Peer.PID != os.Getpid() || peer.Peer.UID != uint32(os.Getuid()) {
			t.Fatalf("unexpected peer credentials: %+v", peer.Peer)
		}
	case err := <-acceptErr:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
