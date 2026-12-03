//go:build windows

package runtimeipc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ErrWindowsPeerAuthentication = errors.New("runtime IPC Windows peer authentication failed")
	errPipeClientDisconnected    = errors.New("runtime IPC named-pipe client disconnected before accept")
	pipeNamePattern              = regexp.MustCompile(`^\\\\\.\\pipe\\pride-plugin-[A-Za-z0-9._-]{16,96}$`)
)

const (
	pipeBufferBytes       = MaxFrameBytes + 4
	pipePollMillis        = 50
	maxNamedPipeInstances = 255
)

// WindowsPeerConn is a byte-stream connection authenticated by Windows
// named-pipe process identity. File supports io.Reader and io.Writer.
type WindowsPeerConn struct {
	File    *os.File
	PeerPID uint32
}

// WindowsPeerListener owns a stable host-created named-pipe endpoint. It keeps
// one listening instance available and creates its replacement before handing
// a successfully authenticated connection to the caller.
type WindowsPeerListener struct {
	acceptMu sync.Mutex
	mu       sync.Mutex
	name     string
	handle   windows.Handle
	security *windows.SECURITY_DESCRIPTOR
	closed   bool
}

// ListenWindowsPeer creates a local-only named pipe whose DACL grants access
// only to the current user. The caller must provide a fresh unpredictable name.
func ListenWindowsPeer(name string) (*WindowsPeerListener, error) {
	if !validWindowsPipeName(name) {
		return nil, fmt.Errorf("%w: invalid named-pipe name", ErrInvalidMessage)
	}
	sid, err := currentUserSID()
	if err != nil {
		return nil, fmt.Errorf("resolve current Windows user: %w", err)
	}
	security, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + sid + ")")
	if err != nil {
		return nil, fmt.Errorf("build named-pipe security descriptor: %w", err)
	}
	listener := &WindowsPeerListener{name: name, security: security}
	handle, err := listener.createInstance()
	if err != nil {
		return nil, err
	}
	listener.handle = handle
	return listener, nil
}

func (l *WindowsPeerListener) createInstance() (windows.Handle, error) {
	namePtr, err := windows.UTF16PtrFromString(l.name)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid named-pipe name", ErrInvalidMessage)
	}
	attributes := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: l.security,
	}
	handle, err := windows.CreateNamedPipe(
		namePtr,
		windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		maxNamedPipeInstances,
		pipeBufferBytes,
		pipeBufferBytes,
		0,
		&attributes,
	)
	if err != nil {
		return 0, fmt.Errorf("create authenticated Plugin IPC named-pipe instance: %w", err)
	}
	return handle, nil
}

// Accept waits for a connection from expectedPID. A client with a different
// kernel-reported PID is disconnected and does not consume the stable endpoint.
// Accept calls are serialized so exactly one instance is being handed off at a
// time; a replacement instance is created before a successful return.
func (l *WindowsPeerListener) AcceptPeer(ctx context.Context) (*WindowsPeerConn, error) {
	if l == nil || ctx == nil {
		return nil, ErrInvalidMessage
	}
	l.acceptMu.Lock()
	defer l.acceptMu.Unlock()

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		l.mu.Lock()
		if l.closed || l.handle == 0 {
			l.mu.Unlock()
			return nil, net.ErrClosed
		}
		handle := l.handle
		l.mu.Unlock()

		if err := connectNamedPipe(ctx, handle); err != nil {
			if errors.Is(err, errPipeClientDisconnected) {
				// A client may connect and close immediately after performing
				// its own server-PID check. Treat that abandoned connection as
				// transient and keep the stable listener available.
				if disconnectErr := windows.DisconnectNamedPipe(handle); disconnectErr != nil &&
					!errors.Is(disconnectErr, windows.ERROR_PIPE_NOT_CONNECTED) &&
					!errors.Is(disconnectErr, windows.ERROR_NO_DATA) {
					l.mu.Lock()
					closed := l.closed
					l.mu.Unlock()
					if closed {
						return nil, net.ErrClosed
					}
					return nil, fmt.Errorf("disconnect abandoned Plugin IPC client: %w", disconnectErr)
				}
				continue
			}
			l.mu.Lock()
			closed := l.closed
			l.mu.Unlock()
			if closed {
				return nil, net.ErrClosed
			}
			return nil, err
		}

		var peerPID uint32
		if err := windows.GetNamedPipeClientProcessId(handle, &peerPID); err != nil || peerPID == 0 {
			if disconnectErr := windows.DisconnectNamedPipe(handle); disconnectErr != nil &&
				!errors.Is(disconnectErr, windows.ERROR_PIPE_NOT_CONNECTED) &&
				!errors.Is(disconnectErr, windows.ERROR_NO_DATA) {
				l.mu.Lock()
				closed := l.closed
				l.mu.Unlock()
				if closed {
					return nil, net.ErrClosed
				}
				return nil, fmt.Errorf("%w: disconnect rejected named-pipe client: %v", ErrWindowsPeerAuthentication, disconnectErr)
			}
			// Rejecting a local client must not consume the listener. Reuse this
			// instance and continue waiting for the expected process generation.
			continue
		}

		l.mu.Lock()
		if l.closed || l.handle != handle {
			l.mu.Unlock()
			_ = windows.DisconnectNamedPipe(handle)
			return nil, net.ErrClosed
		}
		replacement, err := l.createInstance()
		if err != nil {
			l.closed = true
			l.handle = 0
			l.mu.Unlock()
			_ = windows.CloseHandle(handle)
			return nil, fmt.Errorf("recreate Plugin IPC named-pipe listener: %w", err)
		}
		l.handle = replacement
		l.mu.Unlock()

		file := os.NewFile(uintptr(handle), l.name)
		if file == nil {
			_ = windows.CloseHandle(handle)
			return nil, errors.New("wrap authenticated named-pipe handle")
		}
		return &WindowsPeerConn{File: file, PeerPID: peerPID}, nil
	}
}

// Accept preserves the legacy PID-pinned API. Host reattachment code
// should use AcceptPeer and verify the kernel-reported PID against durable
// process-generation evidence rather than a persisted PID alone.
func (l *WindowsPeerListener) Accept(ctx context.Context, expectedPID uint32) (*WindowsPeerConn, error) {
	if l == nil || ctx == nil || expectedPID == 0 {
		return nil, ErrInvalidMessage
	}
	for {
		connection, err := l.AcceptPeer(ctx)
		if err != nil {
			return nil, err
		}
		if connection.PeerPID == expectedPID {
			return connection, nil
		}
		_ = connection.File.Close()
	}
}

func connectNamedPipe(ctx context.Context, handle windows.Handle) error {
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return fmt.Errorf("create named-pipe connect event: %w", err)
	}
	defer windows.CloseHandle(event)

	overlapped := windows.Overlapped{HEvent: event}
	connectErr := windows.ConnectNamedPipe(handle, &overlapped)
	if connectErr == windows.ERROR_PIPE_CONNECTED {
		return nil
	}
	if errors.Is(connectErr, windows.ERROR_NO_DATA) {
		return errPipeClientDisconnected
	}
	if connectErr != nil && connectErr != windows.ERROR_IO_PENDING {
		return fmt.Errorf("accept Plugin IPC named pipe: %w", connectErr)
	}
	for {
		if err := ctx.Err(); err != nil {
			_ = windows.CancelIoEx(handle, &overlapped)
			var transferred uint32
			_ = windows.GetOverlappedResult(handle, &overlapped, &transferred, true)
			return err
		}
		result, waitErr := windows.WaitForSingleObject(event, pipePollMillis)
		if waitErr != nil {
			_ = windows.CancelIoEx(handle, &overlapped)
			return fmt.Errorf("wait for Plugin IPC peer: %w", waitErr)
		}
		if result == windows.WAIT_OBJECT_0 {
			var transferred uint32
			if err := windows.GetOverlappedResult(handle, &overlapped, &transferred, false); err != nil {
				return fmt.Errorf("complete Plugin IPC connection: %w", err)
			}
			return nil
		}
		if result != uint32(windows.WAIT_TIMEOUT) {
			return fmt.Errorf("unexpected named-pipe wait result: %d", result)
		}
	}
}

func (l *WindowsPeerListener) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	handle := l.handle
	l.handle = 0
	l.mu.Unlock()
	if handle == 0 {
		return nil
	}
	// Cancel a pending overlapped ConnectNamedPipe before closing the active
	// instance so a blocked Accept can observe completion and release its event.
	cancelErr := windows.CancelIoEx(handle, nil)
	if cancelErr != nil && !errors.Is(cancelErr, windows.ERROR_NOT_FOUND) && !errors.Is(cancelErr, windows.ERROR_INVALID_HANDLE) {
		_ = windows.CloseHandle(handle)
		return cancelErr
	}
	err := windows.CloseHandle(handle)
	if errors.Is(err, windows.ERROR_INVALID_HANDLE) {
		return nil
	}
	return err
}

// DialWindowsPeer connects to a host-created local named pipe and authenticates
// the server process using the kernel-reported server PID. expectedPID is
// suitable for initial launch; reconnect flows must verify process generation
// through the host identity boundary instead of persisting this PID.
func DialWindowsPeer(ctx context.Context, name string, expectedPID uint32) (*WindowsPeerConn, error) {
	if ctx == nil || !validWindowsPipeName(name) || expectedPID == 0 {
		return nil, ErrInvalidMessage
	}
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, ErrInvalidMessage
	}
	var handle windows.Handle
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		handle, err = windows.CreateFile(
			namePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED,
			0,
		)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) && !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil, fmt.Errorf("connect to Plugin IPC named pipe: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pipePollMillis * time.Millisecond):
		}
	}
	var peerPID uint32
	peerErr := windows.GetNamedPipeServerProcessId(handle, &peerPID)
	if peerErr != nil || peerPID == 0 || peerPID != expectedPID {
		_ = windows.CloseHandle(handle)
		return nil, ErrWindowsPeerAuthentication
	}
	file := os.NewFile(uintptr(handle), name)
	if file == nil {
		_ = windows.CloseHandle(handle)
		return nil, errors.New("wrap authenticated named-pipe handle")
	}
	return &WindowsPeerConn{File: file, PeerPID: peerPID}, nil
}

func currentUserSID() (string, error) {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String(), nil
}

func validWindowsPipeName(name string) bool {
	return len(name) >= len("\\\\.\\pipe\\pride-plugin-")+16 &&
		len(name) <= 128 && strings.HasPrefix(name, "\\\\.\\pipe\\pride-plugin-") &&
		pipeNamePattern.MatchString(name)
}
