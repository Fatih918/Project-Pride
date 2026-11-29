//go:build windows

package runtimeipc

import (
	"context"
	"errors"
	"fmt"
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
	pipeNamePattern = regexp.MustCompile(`^\\\\.\\pipe\\pride-plugin-[A-Za-z0-9._-]{16,96}$`)
)

const (
	pipeBufferBytes = MaxFrameBytes + 4
	pipePollMillis  = 50
)

// WindowsPeerConn is a byte-stream connection authenticated by Windows
// named-pipe process identity. File supports io.Reader and io.Writer.
type WindowsPeerConn struct {
	File    *os.File
	PeerPID uint32
}

// WindowsPeerListener owns one host-created, single-instance named pipe.
// A listener is intentionally single-accept: each runtime instance receives
// a fresh unpredictable pipe name and exactly one authenticated connection.
type WindowsPeerListener struct {
	mu       sync.Mutex
	name     string
	handle   windows.Handle
	security *windows.SECURITY_DESCRIPTOR
	accepted bool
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
	attributes := windows.SECURITY_ATTRIBUTES{
		Length:             uint32(unsafe.Sizeof(windows.SECURITY_ATTRIBUTES{})),
		SecurityDescriptor: security,
	}
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid named-pipe name", ErrInvalidMessage)
	}
	handle, err := windows.CreateNamedPipe(
		namePtr,
		windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		1,
		pipeBufferBytes,
		pipeBufferBytes,
		0,
		&attributes,
	)
	if err != nil {
		return nil, fmt.Errorf("create authenticated Plugin IPC named pipe: %w", err)
	}
	return &WindowsPeerListener{name: name, handle: handle, security: security}, nil
}

// Accept waits with context cancellation, then authenticates the exact worker
// process ID reported by the kernel for the connected named-pipe client.
func (l *WindowsPeerListener) Accept(ctx context.Context, expectedPID uint32) (*WindowsPeerConn, error) {
	if l == nil || ctx == nil || expectedPID == 0 {
		return nil, ErrInvalidMessage
	}
	l.mu.Lock()
	if l.closed || l.accepted || l.handle == 0 {
		l.mu.Unlock()
		return nil, ErrUnsupportedTransport
	}
	handle := l.handle
	l.mu.Unlock()

	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, fmt.Errorf("create named-pipe connect event: %w", err)
	}
	defer windows.CloseHandle(event)
	overlapped := windows.Overlapped{HEvent: event}
	connectErr := windows.ConnectNamedPipe(handle, &overlapped)
	if connectErr != nil && connectErr != windows.ERROR_IO_PENDING && connectErr != windows.ERROR_PIPE_CONNECTED {
		return nil, fmt.Errorf("accept Plugin IPC named pipe: %w", connectErr)
	}
	if connectErr != windows.ERROR_PIPE_CONNECTED {
		for {
			if err := ctx.Err(); err != nil {
				_ = windows.CancelIoEx(handle, &overlapped)
				var transferred uint32
				_ = windows.GetOverlappedResult(handle, &overlapped, &transferred, true)
				return nil, err
			}
			result, waitErr := windows.WaitForSingleObject(event, pipePollMillis)
			if waitErr != nil {
				_ = windows.CancelIoEx(handle, &overlapped)
				return nil, fmt.Errorf("wait for Plugin IPC peer: %w", waitErr)
			}
			if result == windows.WAIT_OBJECT_0 {
				var transferred uint32
				if err := windows.GetOverlappedResult(handle, &overlapped, &transferred, false); err != nil {
					return nil, fmt.Errorf("complete Plugin IPC connection: %w", err)
				}
				break
			}
			if result != windows.WAIT_TIMEOUT {
				return nil, fmt.Errorf("unexpected named-pipe wait result: %d", result)
			}
		}
	}
	peerPID, err := windows.GetNamedPipeClientProcessId(handle)
	if err != nil || peerPID == 0 || peerPID != expectedPID {
		_ = windows.DisconnectNamedPipe(handle)
		return nil, ErrWindowsPeerAuthentication
	}

	l.mu.Lock()
	if l.closed || l.handle != handle {
		l.mu.Unlock()
		_ = windows.DisconnectNamedPipe(handle)
		return nil, ErrUnsupportedTransport
	}
	l.accepted = true
	l.handle = 0
	l.mu.Unlock()

	file := os.NewFile(uintptr(handle), l.name)
	if file == nil {
		_ = windows.CloseHandle(handle)
		return nil, errors.New("wrap authenticated named-pipe handle")
	}
	return &WindowsPeerConn{File: file, PeerPID: peerPID}, nil
}

func (l *WindowsPeerListener) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	if l.handle == 0 {
		return nil
	}
	err := windows.CloseHandle(l.handle)
	l.handle = 0
	return err
}

// DialWindowsPeer connects to a host-created local named pipe and authenticates
// the server process using the kernel-reported server PID.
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
		waitErr := windows.WaitNamedPipe(namePtr, pipePollMillis)
		if waitErr == nil {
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
		}
		if !errors.Is(waitErr, windows.ERROR_SEM_TIMEOUT) &&
			!errors.Is(waitErr, windows.ERROR_FILE_NOT_FOUND) &&
			waitErr != nil {
			return nil, fmt.Errorf("wait for Plugin IPC named pipe: %w", waitErr)
		}
		time.Sleep(pipePollMillis * time.Millisecond)
	}
	peerPID, peerErr := windows.GetNamedPipeServerProcessId(handle)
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
	return user.User.Sid.String()
}

func validWindowsPipeName(name string) bool {
	return len(name) >= len("\\\\.\\pipe\\pride-plugin-")+16 &&
		len(name) <= 128 && strings.HasPrefix(name, "\\\\.\\pipe\\pride-plugin-") &&
		pipeNamePattern.MatchString(name)
}
