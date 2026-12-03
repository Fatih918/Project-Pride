//go:build windows

package runtimeipc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func testPipeName(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("\\\\.\\pipe\\pride-plugin-%016x", uint64(time.Now().UnixNano()))
}

func awaitAccepted(t *testing.T, ctx context.Context, listener *WindowsPeerListener, expectedPID uint32) *WindowsPeerConn {
	t.Helper()
	type result struct {
		conn *WindowsPeerConn
		err  error
	}
	resultCh := make(chan result, 1)
	go func() {
		conn, err := listener.Accept(ctx, expectedPID)
		resultCh <- result{conn: conn, err: err}
	}()
	select {
	case result := <-resultCh:
		if result.err != nil {
			t.Fatal(result.err)
		}
		return result.conn
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return nil
	}
}

func TestWindowsPeerTransportAuthenticatesBothDirectionsAndRecreatesInstance(t *testing.T) {
	name := testPipeName(t)
	listener, err := ListenWindowsPeer(name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for i := 0; i < 2; i++ {
		client := func() *WindowsPeerConn {
			conn, err := DialWindowsPeer(ctx, name, windows.GetCurrentProcessId())
			if err != nil {
				t.Fatal(err)
			}
			return conn
		}()
		server := awaitAccepted(t, ctx, listener, windows.GetCurrentProcessId())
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
		_ = client.File.Close()
		_ = server.File.Close()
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
	_, err = DialWindowsPeer(ctx, name, windows.GetCurrentProcessId()+1)
	if !errors.Is(err, ErrWindowsPeerAuthentication) {
		t.Fatalf("expected client-side server PID rejection, got %v", err)
	}

	// Start accepting only after the rejected client has already closed. This
	// exercises ConnectNamedPipe's ERROR_NO_DATA abandoned-client path.
	accepted := make(chan error, 1)
	go func() {
		conn, err := listener.Accept(ctx, windows.GetCurrentProcessId())
		if conn != nil {
			_ = conn.File.Close()
		}
		accepted <- err
	}()

	// The listener must tolerate the abandoned connection and accept a valid one.
	client, err := DialWindowsPeer(ctx, name, windows.GetCurrentProcessId())
	if err != nil {
		t.Fatalf("listener unavailable after rejected server PID: %v", err)
	}
	defer client.File.Close()

	select {
	case err := <-accepted:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

// TestWindowsPeerDialSubprocess is invoked as a helper process to create a
// kernel-authenticated client PID that differs from the parent test process.
// It deliberately uses raw CreateFile rather than DialWindowsPeer: the server
// is expected to reject this client immediately, so client-side server-PID
// authentication would race with the server's rejection and disconnect.
func TestWindowsPeerDialSubprocess(t *testing.T) {
	if os.Getenv("PRIDE_PIPE_DIAL_HELPER") != "1" {
		return
	}
	name := os.Getenv("PRIDE_PIPE_NAME")
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "encode helper pipe name: %v\\n", err)
		os.Exit(2)
	}

	deadline := time.Now().Add(5 * time.Second)
	var handle windows.Handle
	for time.Now().Before(deadline) {
		handle, err = windows.CreateFile(
			namePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			0,
			0,
		)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) && !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			fmt.Fprintf(os.Stderr, "open helper pipe: %v\\n", err)
			os.Exit(3)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if handle == 0 {
		fmt.Fprintf(os.Stderr, "timed out connecting helper pipe: %v\\n", err)
		os.Exit(4)
	}
	defer windows.CloseHandle(handle)

	// The server must disconnect this unauthorized client. Waiting for that
	// disconnect ensures the test observes server-side PID rejection.
	buffer := make([]byte, 1)
	var read uint32
	err = windows.ReadFile(handle, buffer, &read, nil)
	if !errors.Is(err, windows.ERROR_BROKEN_PIPE) && !errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) {
		fmt.Fprintf(os.Stderr, "expected server-side rejection disconnect, ReadFile error = %v\\n", err)
		os.Exit(5)
	}
	os.Exit(0)
}

func TestWindowsPeerTransportRejectsUnexpectedClientPIDWithoutConsumingEndpoint(t *testing.T) {
	name := testPipeName(t)
	listener, err := ListenWindowsPeer(name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	accepted := make(chan struct {
		conn *WindowsPeerConn
		err  error
	}, 1)
	go func() {
		conn, err := listener.Accept(ctx, windows.GetCurrentProcessId())
		accepted <- struct {
			conn *WindowsPeerConn
			err  error
		}{conn: conn, err: err}
	}()

	helper := exec.Command(os.Args[0], "-test.run=^TestWindowsPeerDialSubprocess$")
	helper.Env = append(os.Environ(),
		"PRIDE_PIPE_DIAL_HELPER=1",
		"PRIDE_PIPE_NAME="+name,
	)
	if output, err := helper.CombinedOutput(); err != nil {
		t.Fatalf("unauthorized helper connection failed: %v: %s", err, output)
	}

	client, err := DialWindowsPeer(ctx, name, windows.GetCurrentProcessId())
	if err != nil {
		t.Fatal(err)
	}
	defer client.File.Close()
	select {
	case result := <-accepted:
		if result.err != nil {
			t.Fatal(result.err)
		}
		defer result.conn.File.Close()
		if result.conn.PeerPID != windows.GetCurrentProcessId() {
			t.Fatalf("accepted peer PID = %d, want %d", result.conn.PeerPID, windows.GetCurrentProcessId())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestWindowsPeerTransportSerializesConcurrentAcceptCalls(t *testing.T) {
	name := testPipeName(t)
	listener, err := ListenWindowsPeer(name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	const connections = 2
	type acceptResult struct {
		conn *WindowsPeerConn
		err  error
	}
	accepted := make(chan acceptResult, connections)
	var accepts sync.WaitGroup
	for i := 0; i < connections; i++ {
		accepts.Add(1)
		go func() {
			defer accepts.Done()
			conn, err := listener.Accept(ctx, windows.GetCurrentProcessId())
			accepted <- acceptResult{conn: conn, err: err}
		}()
	}

	// Keep each client connected until its matching Accept has completed.
	// This still queues concurrent Accept calls, but avoids making the test
	// depend on scheduler timing while the listener replaces its pipe instance.
	for i := 0; i < connections; i++ {
		client, err := DialWindowsPeer(ctx, name, windows.GetCurrentProcessId())
		if err != nil {
			t.Fatal(err)
		}
		select {
		case result := <-accepted:
			if result.err != nil {
				_ = client.File.Close()
				t.Fatal(result.err)
			}
			if result.conn == nil {
				_ = client.File.Close()
				t.Fatal("Accept returned a nil connection")
			}
			_ = result.conn.File.Close()
		case <-ctx.Done():
			_ = client.File.Close()
			t.Fatal(ctx.Err())
		}
		_ = client.File.Close()
	}
	accepts.Wait()
}

func TestWindowsPeerTransportCloseUnblocksAccept(t *testing.T) {
	name := testPipeName(t)
	listener, err := ListenWindowsPeer(name)
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan error, 1)
	go func() {
		_, err := listener.Accept(context.Background(), windows.GetCurrentProcessId())
		accepted <- err
	}()
	time.Sleep(100 * time.Millisecond)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-accepted:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("Accept() after Close() = %v, want closed listener", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not unblock Accept")
	}
	if err := listener.Close(); err != nil {
		t.Fatalf("second Close() = %v", err)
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

func TestWindowsPeerListenerAcceptPeerReturnsKernelIdentity(t *testing.T) {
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
		conn, err := listener.AcceptPeer(ctx)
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

	select {
	case peer := <-accepted:
		defer peer.File.Close()
		if peer.PeerPID != windows.GetCurrentProcessId() {
			t.Fatalf("peer PID = %d, want %d", peer.PeerPID, windows.GetCurrentProcessId())
		}
	case err := <-acceptErr:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
