//go:build linux

package ipc

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

const (
	credentialSocketMode os.FileMode = 0660
	maxUnixSocketPathBytes = 107
)

var (
	ErrInvalidSocketConfig = errors.New("invalid Linux credential socket configuration")
	ErrInsecureSocketDirectory = errors.New("Linux credential socket directory is not securely provisioned")
	ErrSocketPathExists = errors.New("Linux credential socket path already exists")
)

// UnixSocketConfig describes a socket inside a pre-provisioned directory.
// The directory and socket are owned by OwnerUID:GroupGID. The directory must
// be owner-writable, group-traversable, and not writable by group or others.
// Production deployment should use a root-owned directory and a dedicated
// client group; this package never creates or repairs the directory.
type UnixSocketConfig struct {
	Path string
	OwnerUID uint32
	GroupGID uint32
}

// UnixSocketListener owns one Linux Unix-domain socket path. It does not
// authenticate peers or serve gRPC; accepted connections must pass through
// CaptureUnixPeer and the Host identity registry before any request is used.
type UnixSocketListener struct {
	listener *net.UnixListener
	path string
	device uint64
	inode uint64
	closeOnce sync.Once
	closeErr error
}

// ListenCredentialSocket creates a local-only Unix-domain socket with
// root/control-plane-managed filesystem permissions. It refuses to remove or
// replace any pre-existing path, including stale sockets.
func ListenCredentialSocket(cfg UnixSocketConfig) (*UnixSocketListener, error) {
	if !validSocketConfig(cfg) {
		return nil, ErrInvalidSocketConfig
	}
	dir := filepath.Dir(cfg.Path)
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir {
		return nil, fmt.Errorf("%w: socket directory must exist and contain no symlink components", ErrInsecureSocketDirectory)
	}
	if err := verifySocketDirectory(dir, cfg.OwnerUID, cfg.GroupGID); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(cfg.Path); err == nil {
		return nil, ErrSocketPathExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect credential socket path: %w", err)
	}

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: cfg.Path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("listen on credential Unix socket: %w", err)
	}
	listener.SetUnlinkOnClose(false)

	info, err := os.Lstat(cfg.Path)
	if err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("inspect newly created credential socket: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode()&os.ModeSocket != 0 {
		_ = listener.Close()
		return nil, ErrInsecureSocketDirectory
	}
	owned := &UnixSocketListener{
		listener: listener,
		path: cfg.Path,
		device: uint64(stat.Dev),
		inode: stat.Ino,
	}
	fail := func(cause error) (*UnixSocketListener, error) {
		_ = owned.Close()
		return nil, cause
	}
	if err := os.Chown(cfg.Path, int(cfg.OwnerUID), int(cfg.GroupGID)); err != nil {
		return fail(fmt.Errorf("set credential socket ownership: %w", err))
	}
	if err := os.Chmod(cfg.Path, credentialSocketMode); err != nil {
		return fail(fmt.Errorf("set credential socket permissions: %w", err))
	}
	if err := verifySocketFile(cfg.Path, cfg.OwnerUID, cfg.GroupGID); err != nil {
		return fail(err)
	}
	return owned, nil
}

func (l *UnixSocketListener) Accept() (net.Conn, error) {
	if l == nil || l.listener == nil {
		return nil, net.ErrClosed
	}
	return l.listener.Accept()
}

func (l *UnixSocketListener) Addr() net.Addr {
	if l == nil || l.listener == nil {
		return nil
	}
	return l.listener.Addr()
}

func (l *UnixSocketListener) Close() error {
	if l == nil {
		return nil
	}
	l.closeOnce.Do(func() {
		if l.listener != nil {
			l.closeErr = l.listener.Close()
		}
		if sameSocketIdentity(l.path, l.device, l.inode) {
			if err := os.Remove(l.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				l.closeErr = errors.Join(l.closeErr, fmt.Errorf("remove owned credential socket: %w", err))
			}
		}
	})
	return l.closeErr
}

func validSocketConfig(cfg UnixSocketConfig) bool {
	return cfg.Path != "" && filepath.IsAbs(cfg.Path) &&
		filepath.Clean(cfg.Path) == cfg.Path && filepath.Base(cfg.Path) != "." &&
		filepath.Base(cfg.Path) != string(filepath.Separator) &&
		len(cfg.Path) <= maxUnixSocketPathBytes
}

func verifySocketDirectory(dir string, ownerUID, groupGID uint32) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInsecureSocketDirectory, err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || stat.Uid != ownerUID || stat.Gid != groupGID {
		return ErrInsecureSocketDirectory
	}
	perm := info.Mode().Perm()
	if perm&0700 != 0700 || perm&0010 == 0 || perm&0020 != 0 || perm&0007 != 0 {
		return ErrInsecureSocketDirectory
	}
	return nil
}

func verifySocketFile(path string, ownerUID, groupGID uint32) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect credential socket: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || info.Mode()&os.ModeSocket == 0 ||
		stat.Uid != ownerUID || stat.Gid != groupGID ||
		info.Mode().Perm() != credentialSocketMode {
		return ErrInsecureSocketDirectory
	}
	return nil
}

func sameSocketIdentity(path string, device, inode uint64) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && uint64(stat.Dev) == device && stat.Ino == inode
}
