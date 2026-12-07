//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

var ErrPayloadBrokerSocket = errors.New("payload delegation broker socket is unsafe")

// PayloadBrokerUnixServer owns one filesystem Unix socket. The parent directory
// must already exist and be owned by the broker UID; the server never creates
// directories or removes a pre-existing socket.
type PayloadBrokerUnixServer struct {
	listener *net.UnixListener
	broker   *PayloadDelegationBroker
	path     string
	fileInfo os.FileInfo
}

type PayloadBrokerSocketConfig struct {
	Path       string
	OwnerUID   uint32
	PeerGID    uint32
	SocketMode os.FileMode
}

func ListenPayloadBrokerUnix(config PayloadBrokerSocketConfig, broker *PayloadDelegationBroker) (*PayloadBrokerUnixServer, error) {
	if broker == nil || !filepath.IsAbs(config.Path) || filepath.Clean(config.Path) != config.Path ||
		strings.TrimSpace(config.Path) == "" || len(config.Path) >= 104 {
		return nil, ErrPayloadBrokerSocket
	}
	if config.SocketMode == 0 {
		config.SocketMode = 0660
	}
	if config.SocketMode != 0660 {
		return nil, ErrPayloadBrokerSocket
	}
	parent := filepath.Dir(config.Path)
	parentInfo, err := os.Lstat(parent)
	if err != nil || !parentInfo.IsDir() || parentInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: socket parent is not a real directory", ErrPayloadBrokerSocket)
	}
	parentStat, ok := parentInfo.Sys().(*syscall.Stat_t)
	if !ok || parentStat.Uid != config.OwnerUID || parentInfo.Mode().Perm()&0022 != 0 {
		return nil, fmt.Errorf("%w: socket parent ownership or permissions are unsafe", ErrPayloadBrokerSocket)
	}
	if _, err := os.Lstat(config.Path); err == nil || !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: socket path already exists or cannot be inspected", ErrPayloadBrokerSocket)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: config.Path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("%w: listen: %v", ErrPayloadBrokerSocket, err)
	}
	listener.SetUnlinkOnClose(false)
	cleanup := func() {
		_ = listener.Close()
		_ = os.Remove(config.Path)
	}
	if err := os.Chown(config.Path, int(config.OwnerUID), int(config.PeerGID)); err != nil {
		cleanup()
		return nil, fmt.Errorf("%w: set socket owner: %v", ErrPayloadBrokerSocket, err)
	}
	if err := os.Chmod(config.Path, config.SocketMode); err != nil {
		cleanup()
		return nil, fmt.Errorf("%w: set socket mode: %v", ErrPayloadBrokerSocket, err)
	}
	socketInfo, err := os.Lstat(config.Path)
	if err != nil || socketInfo.Mode()&os.ModeSocket == 0 {
		cleanup()
		return nil, fmt.Errorf("%w: socket disappeared during setup", ErrPayloadBrokerSocket)
	}
	socketStat, ok := socketInfo.Sys().(*syscall.Stat_t)
	if !ok || socketStat.Uid != config.OwnerUID || socketStat.Gid != config.PeerGID ||
		socketInfo.Mode().Perm() != config.SocketMode {
		cleanup()
		return nil, fmt.Errorf("%w: socket metadata read-back mismatch", ErrPayloadBrokerSocket)
	}
	return &PayloadBrokerUnixServer{listener: listener, broker: broker, path: config.Path, fileInfo: socketInfo}, nil
}

// Serve accepts one connection at a time. The broker already bounds each
// request and connection deadline; serial dispatch also bounds concurrent
// privileged operations to one.
func (s *PayloadBrokerUnixServer) Serve(ctx context.Context) error {
	if s == nil || s.listener == nil || s.broker == nil || ctx == nil {
		return ErrPayloadBrokerSocket
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_ = s.listener.SetDeadline(time.Now().Add(250 * time.Millisecond))
		conn, err := s.listener.AcceptUnix()
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		_ = s.broker.ServeConn(ctx, conn)
	}
}

// Close removes only the socket inode created by this server. If another
// process replaced the path, cleanup leaves that replacement untouched.
func (s *PayloadBrokerUnixServer) Close() error {
	if s == nil || s.listener == nil {
		return nil
	}
	closeErr := s.listener.Close()
	// Closing an already-closed listener is expected during idempotent
	// cleanup and must not mask the socket inode verification result.
	if errors.Is(closeErr, net.ErrClosed) {
		closeErr = nil
	}
	current, statErr := os.Lstat(s.path)
	if errors.Is(statErr, os.ErrNotExist) {
		return closeErr
	}
	if statErr != nil {
		return errors.Join(closeErr, statErr)
	}
	if !os.SameFile(s.fileInfo, current) {
		return errors.Join(closeErr, ErrPayloadBrokerSocket)
	}
	removeErr := os.Remove(s.path)
	return errors.Join(closeErr, removeErr)
}
