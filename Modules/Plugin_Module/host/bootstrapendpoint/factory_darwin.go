//go:build darwin

package bootstrapendpoint

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
	"pride-plugin-module/runtimeipc"
)

var (
	ErrInvalidWorkspaceRoot = errors.New("invalid bootstrap workspace root")
	ErrWorkspaceUnavailable = errors.New("bootstrap workspace is unavailable")
)

// DarwinFactory creates private Unix-domain Bootstrap v2 endpoints beneath a
// pre-provisioned, host-owned workspace root. It does not launch processes or
// authorize Plugin execution.
type DarwinFactory struct {
	root string
}

// NewDarwinFactory accepts only an existing canonical private directory owned
// by the current user. The caller remains responsible for the root lifetime.
func NewDarwinFactory(root string) (*DarwinFactory, error) {
	if root == "" || !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return nil, ErrInvalidWorkspaceRoot
	}
	info, err := os.Lstat(root)
	if err != nil {
		return nil, fmt.Errorf("%w: inspect root: %v", ErrInvalidWorkspaceRoot, err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
		return nil, ErrInvalidWorkspaceRoot
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil || resolved != root {
		return nil, ErrInvalidWorkspaceRoot
	}
	var stat unix.Stat_t
	if err := unix.Stat(root, &stat); err != nil || stat.Uid != uint32(os.Getuid()) {
		return nil, ErrInvalidWorkspaceRoot
	}
	return &DarwinFactory{root: root}, nil
}

// Create allocates a generation-specific workspace and a private Unix socket.
// Existing paths are never adopted or removed.
func (f *DarwinFactory) Create(ctx context.Context, request Request) (Endpoint, error) {
	if f == nil || ctx == nil || request.Validate() != nil || request.Platform != PlatformDarwin {
		return nil, ErrInvalidRequest
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	identity := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d",
		request.Identity.InstanceID,
		request.Identity.PluginID,
		request.Identity.PluginVersion,
		request.Identity.ArtifactSHA256,
		request.AttachmentGeneration,
	)
	digest := sha256.Sum256([]byte(identity))
	workspace := filepath.Join(f.root, "r-"+hex.EncodeToString(digest[:8]))
	if err := os.Mkdir(workspace, 0700); err != nil {
		return nil, fmt.Errorf("%w: create private workspace: %v", ErrWorkspaceUnavailable, err)
	}
	workspaceInfo, err := os.Lstat(workspace)
	if err != nil {
		_ = os.Remove(workspace)
		return nil, fmt.Errorf("%w: inspect private workspace: %v", ErrWorkspaceUnavailable, err)
	}
	if !workspaceInfo.IsDir() || workspaceInfo.Mode()&os.ModeSymlink != 0 ||
		workspaceInfo.Mode().Perm()&0077 != 0 {
		_ = os.Remove(workspace)
		return nil, ErrWorkspaceUnavailable
	}
	var workspaceStat unix.Stat_t
	if err := unix.Stat(workspace, &workspaceStat); err != nil || workspaceStat.Uid != uint32(os.Getuid()) {
		_ = os.Remove(workspace)
		return nil, ErrWorkspaceUnavailable
	}

	socketPath := filepath.Join(workspace, "b.sock")
	if len(socketPath) > 100 || strings.IndexByte(socketPath, 0) >= 0 {
		_ = os.Remove(workspace)
		return nil, ErrWorkspaceUnavailable
	}
	listener, err := runtimeipc.ListenUnixPeer(socketPath)
	if err != nil {
		_ = os.Remove(workspace)
		return nil, fmt.Errorf("%w: create Unix endpoint: %v", ErrWorkspaceUnavailable, err)
	}
	if err := ctx.Err(); err != nil {
		_ = listener.Close()
		_ = os.Remove(workspace)
		return nil, err
	}
	return &darwinEndpoint{
		listener:      listener,
		workspace:     workspace,
		workspaceInfo: workspaceInfo,
		descriptor: Descriptor{
			WorkspaceLocator: workspace,
			EndpointLocator:  socketPath,
		},
		connections: make(map[*trackedConn]struct{}),
	}, nil
}

type darwinEndpoint struct {
	listener      *runtimeipc.UnixPeerListener
	workspace     string
	workspaceInfo os.FileInfo
	descriptor    Descriptor
	mu            sync.Mutex
	closed        bool
	connections   map[*trackedConn]struct{}
	closeOnce     sync.Once
	closeErr      error
}

func (e *darwinEndpoint) Descriptor() Descriptor {
	if e == nil {
		return Descriptor{}
	}
	return e.descriptor
}

func (e *darwinEndpoint) AcceptPeer(ctx context.Context) (PeerConnection, error) {
	if e == nil || e.listener == nil || ctx == nil {
		return PeerConnection{}, ErrEndpointUnavailable
	}
	accepted, err := e.listener.AcceptPeer(ctx)
	if err != nil {
		return PeerConnection{}, err
	}
	if accepted == nil || accepted.Conn == nil || accepted.Peer.PID <= 0 {
		if accepted != nil && accepted.Conn != nil {
			_ = accepted.Conn.Close()
		}
		return PeerConnection{}, ErrEndpointUnavailable
	}

	var connection *trackedConn
	connection = &trackedConn{
		Conn: accepted.Conn,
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
		Peer: PeerIdentity{
			PID: int64(accepted.Peer.PID),
			UID: accepted.Peer.UID,
			GID: accepted.Peer.GID,
		},
	}, nil
}

func (e *darwinEndpoint) Close() error {
	if e == nil {
		return nil
	}
	e.closeOnce.Do(func() {
		e.mu.Lock()
		e.closed = true
		connections := make([]*trackedConn, 0, len(e.connections))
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
		current, statErr := os.Lstat(e.workspace)
		if statErr == nil && os.SameFile(current, e.workspaceInfo) {
			if removeErr := os.Remove(e.workspace); e.closeErr == nil {
				e.closeErr = removeErr
			}
		} else if statErr != nil && !os.IsNotExist(statErr) && e.closeErr == nil {
			e.closeErr = statErr
		}
	})
	return e.closeErr
}

var _ Endpoint = (*darwinEndpoint)(nil)
var _ Factory = (*DarwinFactory)(nil)
