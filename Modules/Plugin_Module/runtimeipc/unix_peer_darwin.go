//go:build darwin

package runtimeipc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

var (
	ErrPeerAuthentication   = errors.New("runtime IPC peer authentication failed")
	ErrUnsupportedTransport = errors.New("runtime IPC transport is unsupported on this platform")
)

type PeerCredentials struct {
	PID int
	UID uint32
	GID uint32
}

const (
	darwinSOLocal       = 0
	darwinLocalPeerCred = 1
	darwinLocalPeerPID  = 2
)

type UnixPeerConn struct {
	Conn *net.UnixConn
	Peer PeerCredentials
}

type UnixPeerListener struct {
	listener   *net.UnixListener
	path       string
	socketInfo os.FileInfo
	acceptMu   sync.Mutex
	mu         sync.Mutex
	closed     bool
}

func ListenUnixPeer(path string) (*UnixPeerListener, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || len(path) > 100 {
		return nil, fmt.Errorf("%w: socket path must be absolute and bounded", ErrInvalidMessage)
	}
	parent := filepath.Dir(path)
	resolvedParent, err := filepath.EvalSymlinks(parent)
	if err != nil || resolvedParent != parent {
		return nil, fmt.Errorf("%w: IPC directory path contains a symlink", ErrPeerAuthentication)
	}
	info, err := os.Lstat(parent)
	if err != nil {
		return nil, fmt.Errorf("inspect IPC directory: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("%w: IPC directory must be a private non-symlink directory", ErrPeerAuthentication)
	}
	var directoryStat unix.Stat_t
	if err := unix.Stat(parent, &directoryStat); err != nil {
		return nil, fmt.Errorf("inspect IPC directory ownership: %w", err)
	}
	if directoryStat.Uid != uint32(os.Getuid()) {
		return nil, fmt.Errorf("%w: IPC directory owner mismatch", ErrPeerAuthentication)
	}
	if _, err := os.Lstat(path); err == nil {
		return nil, fmt.Errorf("%w: IPC socket path already exists", ErrPeerAuthentication)
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("inspect IPC socket path: %w", err)
	}

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("create runtime IPC socket: %w", err)
	}
	cleanup := func(cause error) (*UnixPeerListener, error) {
		_ = listener.Close()
		_ = os.Remove(path)
		return nil, cause
	}
	if err := os.Chmod(path, 0600); err != nil {
		return cleanup(fmt.Errorf("secure runtime IPC socket: %w", err))
	}
	socketInfo, err := os.Lstat(path)
	if err != nil {
		return cleanup(fmt.Errorf("inspect created runtime IPC socket: %w", err))
	}
	if socketInfo.Mode()&os.ModeSocket == 0 || socketInfo.Mode()&os.ModeSymlink != 0 {
		return cleanup(fmt.Errorf("%w: created path is not a socket", ErrPeerAuthentication))
	}
	return &UnixPeerListener{listener: listener, path: path, socketInfo: socketInfo}, nil
}

func (l *UnixPeerListener) AcceptPeer(ctx context.Context) (*UnixPeerConn, error) {
	if l == nil || ctx == nil {
		return nil, ErrInvalidMessage
	}
	// net.UnixListener deadlines are shared by all Accept calls. Serialize
	// accepts so one caller cannot change another caller's deadline.
	l.acceptMu.Lock()
	defer l.acceptMu.Unlock()

	l.mu.Lock()
	if l.closed || l.listener == nil {
		l.mu.Unlock()
		return nil, net.ErrClosed
	}
	listener := l.listener
	l.mu.Unlock()

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		deadline := time.Now().Add(100 * time.Millisecond)
		if contextDeadline, ok := ctx.Deadline(); ok && contextDeadline.Before(deadline) {
			deadline = contextDeadline
		}
		if err := listener.SetDeadline(deadline); err != nil {
			return nil, fmt.Errorf("set IPC accept deadline: %w", err)
		}
		conn, err := listener.AcceptUnix()
		if err != nil {
			if networkErr, ok := err.(net.Error); ok && networkErr.Timeout() {
				continue
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("accept runtime IPC peer: %w", err)
		}
		credentials, err := darwinPeerCredentials(conn)
		if err != nil || credentials.UID != uint32(os.Getuid()) {
			// A rejected local client must not consume the persistent endpoint.
			_ = conn.Close()
			continue
		}
		return &UnixPeerConn{Conn: conn, Peer: credentials}, nil
	}
}

// Accept preserves the legacy PID-pinned API. New host reattachment code
// should use AcceptPeer and verify the returned PID against durable process-
// generation evidence instead of treating a persisted PID as identity.
func (l *UnixPeerListener) Accept(ctx context.Context, expectedPID int) (*UnixPeerConn, error) {
	if l == nil || ctx == nil || expectedPID <= 0 {
		return nil, ErrInvalidMessage
	}
	for {
		connection, err := l.AcceptPeer(ctx)
		if err != nil {
			return nil, err
		}
		if connection.Peer.PID == expectedPID {
			return connection, nil
		}
		_ = connection.Conn.Close()
	}
}

func (l *UnixPeerListener) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	listener := l.listener
	l.mu.Unlock()
	if listener == nil {
		return nil
	}
	// Closing the net listener unblocks a pending Accept without waiting for
	// acceptMu, which is held by the blocked accept operation.
	err := listener.Close()
	current, statErr := os.Lstat(l.path)
	if statErr == nil && os.SameFile(current, l.socketInfo) {
		if removeErr := os.Remove(l.path); err == nil {
			err = removeErr
		}
	}
	return err
}

func DialUnixPeer(ctx context.Context, path string, expectedPID int) (*UnixPeerConn, error) {
	if ctx == nil || !filepath.IsAbs(path) || filepath.Clean(path) != path || expectedPID <= 0 {
		return nil, ErrInvalidMessage
	}
	connection, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("connect runtime IPC socket: %w", err)
	}
	conn, ok := connection.(*net.UnixConn)
	if !ok {
		_ = connection.Close()
		return nil, ErrUnsupportedTransport
	}
	credentials, err := darwinPeerCredentials(conn)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if credentials.PID != expectedPID || credentials.UID != uint32(os.Getuid()) {
		_ = conn.Close()
		return nil, ErrPeerAuthentication
	}
	return &UnixPeerConn{Conn: conn, Peer: credentials}, nil
}

func darwinPeerCredentials(conn *net.UnixConn) (PeerCredentials, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return PeerCredentials{}, fmt.Errorf("get IPC socket handle: %w", err)
	}
	var pid, uid, gid int
	var controlErr error
	if err := raw.Control(func(fd uintptr) {
		pid, controlErr = unix.GetsockoptInt(int(fd), darwinSOLocal, darwinLocalPeerPID)
		if controlErr != nil {
			return
		}
		credentials, credentialErr := unix.GetsockoptXucred(int(fd), darwinSOLocal, darwinLocalPeerCred)
		if credentialErr != nil {
			controlErr = credentialErr
			return
		}
		if credentials == nil || credentials.Ngroups < 0 {
			controlErr = ErrPeerAuthentication
			return
		}
		uid = int(credentials.Uid)
		if credentials.Ngroups > 0 {
			gid = int(credentials.Groups[0])
		}
	}); err != nil {
		return PeerCredentials{}, fmt.Errorf("inspect IPC peer credentials: %w", err)
	}
	if controlErr != nil || pid <= 0 || uid < 0 {
		return PeerCredentials{}, ErrPeerAuthentication
	}
	return PeerCredentials{PID: pid, UID: uint32(uid), GID: uint32(gid)}, nil
}
