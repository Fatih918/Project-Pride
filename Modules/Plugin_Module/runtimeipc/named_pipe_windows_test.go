//go:build windows

package runtimeipc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func testPipeName(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("\\\\.\\pipe\\pride-plugin-%016x", uint64(time.Now().UnixNano()))
}

func TestWindowsPeerTransportAuthenticatesBothDirections(t *testing.T) {
	name := testPipeName(t)
	listener, err := ListenWindowsPeer(name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	accepted := make(chan *WindowsPeerConn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := listener.Accept(ctx, windows.GetCurrentProcessId())
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- conn
	}()

	client, err := DialWindowsPeer(ctx, name, windows.GetCurrentProcessId())
	if err != nil {
		t.Fatal(err)
	}
	defer client.File.Close()

	var server *WindowsPeerConn
	select {
	case server = <-accepted:
	case err := <-acceptErr:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer server.File.Close()

	if client.PeerPID != windows.GetCurrentProcessId() || server.PeerPID != windows.GetCurrentProcessId() {
		t.Fatalf("unexpected peer identities: client=%d server=%d", client.PeerPID, server.PeerPID)
	}
	if _, err := client.File.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 4)
	if _, err := server.File.Read(buffer); err != nil {
		t.Fatal(err)
	}
	if string(buffer) != "ping" {
		t.Fatalf("unexpected pipe payload %q", buffer)
	}
}

func TestWindowsPeerTransportRejectsUnexpectedServerPID(t *testing.T) {
	name := testPipeName(t)
	listener, err := ListenWindowsPeer(name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	accepted := make(chan *WindowsPeerConn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := listener.Accept(ctx, windows.GetCurrentProcessId())
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- conn
	}()

	_, err = DialWindowsPeer(ctx, name, windows.GetCurrentProcessId()+1)
	if !errors.Is(err, ErrWindowsPeerAuthentication) {
		t.Fatalf("expected client-side server PID rejection, got %v", err)
	}
	// The client closes the pipe immediately after rejecting the server PID.
	// The server may therefore observe either the connected peer or a closed
	// pipe while completing its overlapped accept; neither changes the
	// client-side authentication assertion above.
	select {
	case conn := <-accepted:
		_ = conn.File.Close()
	case err := <-acceptErr:
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			t.Fatalf("server accept did not complete after client connection: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestWindowsPeerTransportRejectsUnexpectedClientPID(t *testing.T) {
	name := testPipeName(t)
	listener, err := ListenWindowsPeer(name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := listener.Accept(ctx, windows.GetCurrentProcessId()+1)
		if conn != nil {
			_ = conn.File.Close()
		}
		acceptErr <- err
	}()

	client, err := DialWindowsPeer(ctx, name, windows.GetCurrentProcessId())
	if err != nil {
		t.Fatal(err)
	}
	// Keep the client connected until the server has queried the kernel peer
	// PID. Closing immediately after Dial races the server's overlapped
	// ConnectNamedPipe completion and can surface ERROR_NO_DATA/PIPE_CLOSING
	// before the authentication assertion is reached.
	defer client.File.Close()
	select {
	case err := <-acceptErr:
		if !errors.Is(err, ErrWindowsPeerAuthentication) {
			t.Fatalf("expected server-side client PID rejection, got %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestWindowsPeerTransportAcceptHonorsCancellation(t *testing.T) {
	name := testPipeName(t)
	listener, err := ListenWindowsPeer(name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = listener.Accept(ctx, windows.GetCurrentProcessId())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
}

func TestWindowsPeerTransportRejectsInvalidPipeName(t *testing.T) {
	if _, err := ListenWindowsPeer(os.TempDir()); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("expected invalid pipe name error, got %v", err)
	}
}
