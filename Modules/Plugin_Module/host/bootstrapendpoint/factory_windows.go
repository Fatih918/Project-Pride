//go:build windows

package bootstrapendpoint

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"pride-plugin-module/runtimeipc"
)

var ErrWindowsEndpointUnavailable = errors.New("Windows bootstrap endpoint is unavailable")

// WindowsFactory creates a private, local-only named-pipe Bootstrap v2
// endpoint. Windows uses a logical workspace locator because the transport
// endpoint is an OS-managed named pipe rather than a filesystem socket.
// It does not launch processes or authorize Plugin execution.
type WindowsFactory struct{}

// NewWindowsFactory returns the Windows named-pipe factory.
func NewWindowsFactory() *WindowsFactory { return &WindowsFactory{} }

// Create allocates an unpredictable pipe name. runtimeipc applies a protected
// DACL for the current user and rejects remote clients; peer PID is captured
// from the kernel when a client connects.
func (f *WindowsFactory) Create(ctx context.Context, request Request) (Endpoint, error) {
	if f == nil || ctx == nil || request.Validate() != nil || request.Platform != PlatformWindows {
		return nil, ErrInvalidRequest
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, fmt.Errorf("%w: generate endpoint identity: %v", ErrWindowsEndpointUnavailable, err)
	}
	id := hex.EncodeToString(nonce[:])
	pipeName := `\\.\pipe\pride-plugin-` + id
	listener, err := runtimeipc.ListenWindowsPeer(pipeName)
	if err != nil {
		return nil, fmt.Errorf("%w: create named pipe: %v", ErrWindowsEndpointUnavailable, err)
	}
	if err := ctx.Err(); err != nil {
		_ = listener.Close()
		return nil, err
	}

	return &windowsEndpoint{
		listener: listener,
		descriptor: Descriptor{
			WorkspaceLocator: "windows-bootstrap-workspace://" + id,
			EndpointLocator:  pipeName,
		},
		connections: make(map[*windowsPipeConn]struct{}),
	}, nil
}

type windowsEndpoint struct {
	listener    *runtimeipc.WindowsPeerListener
	descriptor  Descriptor
	mu          sync.Mutex
	closed      bool
	connections map[*windowsPipeConn]struct{}
	closeOnce   sync.Once
	closeErr    error
}

func (e *windowsEndpoint) Descriptor() Descriptor {
	if e == nil {
		return Descriptor{}
	}
	return e.descriptor
}

func (e *windowsEndpoint) AcceptPeer(ctx context.Context) (PeerConnection, error) {
	if e == nil || e.listener == nil || ctx == nil {
		return PeerConnection{}, ErrEndpointUnavailable
	}
	accepted, err := e.listener.AcceptPeer(ctx)
	if err != nil {
		return PeerConnection{}, err
	}
	if accepted == nil || accepted.File == nil || accepted.PeerPID == 0 {
		if accepted != nil && accepted.File != nil {
			_ = accepted.File.Close()
		}
		return PeerConnection{}, ErrEndpointUnavailable
	}

	var connection *windowsPipeConn
	connection = &windowsPipeConn{
		file: accepted.File,
		addr: windowsPipeAddr(e.descriptor.EndpointLocator),
		onClose: func() {
			e.mu.Lock()
			delete(e.connections, connection)
			e.mu.Unlock()
		},
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		_ = connection.Close()
		return PeerConnection{}, ErrEndpointUnavailable
	}
	e.connections[connection] = struct{}{}
	e.mu.Unlock()

	return PeerConnection{
		Conn: connection,
		Peer: PeerIdentity{PID: int64(accepted.PeerPID)},
	}, nil
}

func (e *windowsEndpoint) Close() error {
	if e == nil {
		return nil
	}
	e.closeOnce.Do(func() {
		e.mu.Lock()
		e.closed = true
		connections := make([]*windowsPipeConn, 0, len(e.connections))
		for connection := range e.connections {
			connections = append(connections, connection)
		}
		e.mu.Unlock()

		if e.listener != nil {
			e.closeErr = e.listener.Close()
		}
		for _, connection := range connections {
			if err := connection.Close(); e.closeErr == nil {
				e.closeErr = err
			}
		}
	})
	return e.closeErr
}

type windowsPipeConn struct {
	file      *os.File
	addr      net.Addr
	closeOnce sync.Once
	closeErr  error
	onClose   func()
}

func (c *windowsPipeConn) Read(p []byte) (int, error)  { return c.file.Read(p) }
func (c *windowsPipeConn) Write(p []byte) (int, error) { return c.file.Write(p) }
func (c *windowsPipeConn) LocalAddr() net.Addr         { return c.addr }
func (c *windowsPipeConn) RemoteAddr() net.Addr        { return c.addr }
func (c *windowsPipeConn) SetDeadline(t time.Time) error {
	return c.file.SetDeadline(t)
}
func (c *windowsPipeConn) SetReadDeadline(t time.Time) error {
	return c.file.SetReadDeadline(t)
}
func (c *windowsPipeConn) SetWriteDeadline(t time.Time) error {
	return c.file.SetWriteDeadline(t)
}
func (c *windowsPipeConn) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.closeErr = c.file.Close()
		if c.onClose != nil {
			c.onClose()
		}
	})
	return c.closeErr
}

type windowsPipeAddr string

func (a windowsPipeAddr) Network() string { return "windows-named-pipe" }
func (a windowsPipeAddr) String() string  { return string(a) }

var _ net.Conn = (*windowsPipeConn)(nil)
var _ Endpoint = (*windowsEndpoint)(nil)
var _ Factory = (*WindowsFactory)(nil)
