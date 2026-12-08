//go:build linux

package linux

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

var ErrPayloadBrokerProcess = errors.New("payload broker process configuration or lifecycle is invalid")

type fixedPayloadBrokerSystemdUnitReader struct {
	unitName string
	reader   SystemdUnitReader
}

func (r fixedPayloadBrokerSystemdUnitReader) ReadUnit(ctx context.Context, unitName string) (SystemdUnitSnapshot, error) {
	if r.reader == nil || unitName != r.unitName {
		return SystemdUnitSnapshot{}, ErrPayloadBrokerBinding
	}
	return r.reader.ReadUnit(ctx, unitName)
}

type PayloadBrokerProcessConfig struct {
	Version         int    `json:"version"`
	DatabasePath    string `json:"database_path"`
	CgroupRoot      string `json:"cgroup_root"`
	HostUnit        string `json:"host_unit"`
	IdentityFile    string `json:"identity_file"`
	HostSessionFile string `json:"host_session_file"`
	SocketPath      string `json:"socket_path"`
	// BootstrapGID is the shared pride-bootstrap socket group GID, not the
	// primary GID returned by SO_PEERCRED for an individual Bootstrap account.
	BootstrapGID uint32 `json:"bootstrap_gid"`
}

func (c PayloadBrokerProcessConfig) Validate() error {
	if c.Version != 1 || !validAbsoluteCleanPath(c.DatabasePath) ||
		!validAbsoluteCleanPath(c.CgroupRoot) || c.CgroupRoot == "/" ||
		!validSystemdServiceName(c.HostUnit) || !validAbsoluteCleanPath(c.IdentityFile) ||
		!validAbsoluteCleanPath(c.HostSessionFile) || !validAbsoluteCleanPath(c.SocketPath) ||
		len(c.SocketPath) >= 104 || c.BootstrapGID == 0 {
		return ErrPayloadBrokerProcess
	}
	return nil
}

// LoadPayloadBrokerProcessConfig accepts only a root-owned, mode-0600 regular
// file. The service never accepts privileged paths or identities from argv.
func LoadPayloadBrokerProcessConfig(path string) (PayloadBrokerProcessConfig, error) {
	return loadPayloadBrokerProcessConfig(path, 0)
}

func loadPayloadBrokerProcessConfig(path string, ownerUID uint32) (PayloadBrokerProcessConfig, error) {
	data, err := readPayloadBrokerTrustedFile(path, ownerUID, 64*1024)
	if err != nil {
		return PayloadBrokerProcessConfig{}, err
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var config PayloadBrokerProcessConfig
	if err := decoder.Decode(&config); err != nil || config.Validate() != nil {
		return PayloadBrokerProcessConfig{}, errors.Join(ErrPayloadBrokerProcess, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return PayloadBrokerProcessConfig{}, ErrPayloadBrokerProcess
	}
	return config, nil
}

// RunSystemdPayloadBroker composes a read-only binding reader, live systemd
// manager reader, per-request Host session and identity providers, and the
// fixed cgroup backend. The process is intended to be socket-activated by
// pride-payload-broker.socket and remains independent of the Host process.
func RunSystemdPayloadBroker(ctx context.Context, config PayloadBrokerProcessConfig) error {
	if ctx == nil || config.Validate() != nil || os.Geteuid() != 0 {
		return ErrPayloadBrokerProcess
	}
	if err := verifyPayloadBrokerDatabaseFile(config.DatabasePath); err != nil {
		return err
	}
	databaseURI := (&url.URL{Scheme: "file", Path: config.DatabasePath}).String() + "?mode=ro"
	db, err := sql.Open("sqlite", databaseURI)
	if err != nil {
		return fmt.Errorf("%w: open binding database: %v", ErrPayloadBrokerProcess, err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("%w: ping binding database: %v", ErrPayloadBrokerProcess, err)
	}
	bindings, err := NewSQLiteCgroupBindingReader(db)
	if err != nil {
		return err
	}
	systemdReader, err := NewSystemdDBusUnitReader()
	if err != nil {
		return err
	}
	defer systemdReader.Close()
	hostSession, err := NewFilePayloadBrokerHostSessionProvider(config.HostSessionFile, 0)
	if err != nil {
		return err
	}
	identities, err := NewFilePayloadBrokerIdentityProvider(config.IdentityFile, 0, config.BootstrapGID)
	if err != nil {
		return err
	}
	unitReader := fixedPayloadBrokerSystemdUnitReader{unitName: config.HostUnit, reader: systemdReader}
	resolver, err := NewSQLitePayloadBrokerBindingResolverWithSessionProvider(bindings, hostSession, unitReader, identities)
	if err != nil {
		return err
	}
	operations, err := NewSystemdPayloadBrokerOperations(unitReader, config.CgroupRoot)
	if err != nil {
		return err
	}
	broker, err := NewPayloadDelegationBroker(resolver, operations)
	if err != nil {
		return err
	}
	listener, err := systemdActivatedPayloadBrokerListener(config.SocketPath, config.BootstrapGID)
	if err != nil {
		return err
	}
	return ServePayloadBrokerListener(ctx, listener, broker)
}

func verifyPayloadBrokerDatabaseFile(path string) error {
	fd, err := openPayloadBrokerTrustedFile(path, 0)
	if err != nil {
		return errors.Join(ErrPayloadBrokerProcess, err)
	}
	defer unix.Close(fd)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG ||
		stat.Uid != 0 || stat.Nlink != 1 || stat.Mode&0400 == 0 || stat.Mode&0022 != 0 {
		return errors.Join(ErrPayloadBrokerProcess, err)
	}
	return nil
}

func systemdActivatedPayloadBrokerListener(socketPath string, bootstrapGID uint32) (*net.UnixListener, error) {
	return systemdActivatedPayloadBrokerListenerFor(socketPath, 0, bootstrapGID)
}

func systemdActivatedPayloadBrokerListenerFor(socketPath string, ownerUID, bootstrapGID uint32) (*net.UnixListener, error) {
	if !validAbsoluteCleanPath(socketPath) || bootstrapGID == 0 {
		return nil, ErrPayloadBrokerProcess
	}
	pid, pidErr := strconv.Atoi(os.Getenv("LISTEN_PID"))
	fds, fdsErr := strconv.Atoi(os.Getenv("LISTEN_FDS"))
	if pidErr != nil || fdsErr != nil || pid != os.Getpid() || fds != 1 {
		return nil, fmt.Errorf("%w: expected exactly one systemd-activated descriptor", ErrPayloadBrokerProcess)
	}
	file := os.NewFile(3, "pride-payload-broker.socket")
	if file == nil {
		return nil, ErrPayloadBrokerProcess
	}
	listener, err := net.FileListener(file)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		if listener != nil {
			_ = listener.Close()
		}
		return nil, errors.Join(ErrPayloadBrokerProcess, err, closeErr)
	}
	unixListener, ok := listener.(*net.UnixListener)
	if !ok {
		_ = listener.Close()
		return nil, ErrPayloadBrokerProcess
	}
	unixListener.SetUnlinkOnClose(false)
	address, ok := unixListener.Addr().(*net.UnixAddr)
	if !ok || address.Name != socketPath || address.Net != "unix" {
		_ = unixListener.Close()
		return nil, ErrPayloadBrokerProcess
	}
	raw, err := unixListener.SyscallConn()
	if err != nil {
		_ = unixListener.Close()
		return nil, errors.Join(ErrPayloadBrokerProcess, err)
	}
	var socketType, accepting int
	var controlErr error
	if err := raw.Control(func(fd uintptr) {
		socketType, controlErr = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_TYPE)
		if controlErr == nil {
			accepting, controlErr = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_ACCEPTCONN)
		}
	}); err != nil || controlErr != nil || socketType != unix.SOCK_STREAM || accepting != 1 {
		_ = unixListener.Close()
		return nil, errors.Join(ErrPayloadBrokerProcess, err, controlErr)
	}
	parentPath := socketPath[:strings.LastIndex(socketPath, "/")]
	if parentPath == "" {
		parentPath = "/"
	}
	parentFD, err := openPayloadBrokerTrustedDirectory(parentPath, ownerUID)
	if err != nil {
		_ = unixListener.Close()
		return nil, errors.Join(ErrPayloadBrokerProcess, err)
	}
	_ = unix.Close(parentFD)
	info, err := os.Lstat(socketPath)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0660 {
		_ = unixListener.Close()
		return nil, errors.Join(ErrPayloadBrokerProcess, err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != ownerUID || stat.Gid != bootstrapGID {
		_ = unixListener.Close()
		return nil, ErrPayloadBrokerProcess
	}
	_ = os.Unsetenv("LISTEN_PID")
	_ = os.Unsetenv("LISTEN_FDS")
	_ = os.Unsetenv("LISTEN_FDNAMES")
	return unixListener, nil
}

func ServePayloadBrokerListener(ctx context.Context, listener *net.UnixListener, broker *PayloadDelegationBroker) error {
	if ctx == nil || listener == nil || broker == nil {
		return ErrPayloadBrokerProcess
	}
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		_ = broker.ServeConn(ctx, conn)
	}
}
