//go:build linux

package keystore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

const (
	keyFileMode = 0o600
	dirModeMask = 0o077
)

type LinuxFileStore struct {
	mu          sync.Mutex
	dirFD       int
	expectedUID int
}

// NewLinuxFileStore opens an existing Host-owned directory. The directory must
// be owned by expectedUID and inaccessible to group/other users. Production
// systemd Host deployments should pass UID 0 and use a root-owned directory.
func NewLinuxFileStore(dir string, expectedUID int) (*LinuxFileStore, error) {
	if !filepath.IsAbs(dir) || expectedUID < 0 {
		return nil, errors.New("keystore directory must be absolute and expected UID valid")
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open keystore directory: %w", err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("stat keystore directory: %w", err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || int(st.Uid) != expectedUID || st.Mode&dirModeMask != 0 {
		unix.Close(fd)
		return nil, errors.New("keystore directory ownership or permissions are unsafe")
	}
	return &LinuxFileStore{dirFD: fd, expectedUID: expectedUID}, nil
}

func (s *LinuxFileStore) Close() error {
	if s == nil { return nil }
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dirFD < 0 { return nil }
	fd := s.dirFD
	s.dirFD = -1
	return unix.Close(fd)
}

func (s *LinuxFileStore) Active(ctx context.Context) (Key, error) {
	if err := ctx.Err(); err != nil { return Key{}, err }
	if err := s.lock(unix.LOCK_SH); err != nil { return Key{}, err }
	defer s.unlock()
	id, err := s.readActiveID()
	if err != nil { return Key{}, err }
	return s.readKey(id)
}

func (s *LinuxFileStore) Get(ctx context.Context, id string) (Key, error) {
	if err := ctx.Err(); err != nil { return Key{}, err }
	if !validKeyID(id) { return Key{}, ErrKeyNotFound }
	if err := s.lock(unix.LOCK_SH); err != nil { return Key{}, err }
	defer s.unlock()
	return s.readKey(id)
}

func (s *LinuxFileStore) Rotate(ctx context.Context) (Key, error) {
	if err := ctx.Err(); err != nil { return Key{}, err }
	if err := s.lock(unix.LOCK_EX); err != nil { return Key{}, err }
	defer s.unlock()

	idBytes := make([]byte, 16)
	material := make([]byte, KeySize)
	if _, err := io.ReadFull(rand.Reader, idBytes); err != nil { return Key{}, fmt.Errorf("generate key ID: %w", err) }
	if _, err := io.ReadFull(rand.Reader, material); err != nil { clear(material); return Key{}, fmt.Errorf("generate KEK: %w", err) }
	id := hex.EncodeToString(idBytes)
	if err := s.writeAtomic("key-"+id+".bin", material); err != nil { clear(material); return Key{}, fmt.Errorf("persist KEK: %w", err) }
	if err := s.writeAtomic("active", []byte(id)); err != nil { clear(material); return Key{}, fmt.Errorf("activate KEK: %w", err) }
	return Key{ID: id, Material: material}, nil
}

func (s *LinuxFileStore) lock(how int) error {
	if s == nil { return errors.New("keystore is closed") }
	s.mu.Lock()
	if s.dirFD < 0 { s.mu.Unlock(); return errors.New("keystore is closed") }
	if err := unix.Flock(s.dirFD, how); err != nil { s.mu.Unlock(); return fmt.Errorf("lock keystore: %w", err) }
	return nil
}
func (s *LinuxFileStore) unlock() {
	_ = unix.Flock(s.dirFD, unix.LOCK_UN)
	s.mu.Unlock()
}

func (s *LinuxFileStore) readActiveID() (string, error) {
	data, err := s.readFile("active", 32)
	if err != nil { return "", err }
	id := string(data)
	if !validKeyID(id) { return "", errors.New("active credential key pointer is invalid") }
	return id, nil
}

func (s *LinuxFileStore) readKey(id string) (Key, error) {
	data, err := s.readFile("key-"+id+".bin", KeySize)
	if err != nil {
		if errors.Is(err, unix.ENOENT) { return Key{}, ErrKeyNotFound }
		return Key{}, err
	}
	if len(data) != KeySize { clear(data); return Key{}, errors.New("stored credential KEK has invalid length") }
	return Key{ID: id, Material: data}, nil
}

func (s *LinuxFileStore) readFile(name string, expectedSize int) ([]byte, error) {
	fd, err := unix.Openat(s.dirFD, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil { return nil, err }
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil { return nil, err }
	if st.Mode&unix.S_IFMT != unix.S_IFREG || int(st.Uid) != s.expectedUID || st.Mode&0o777 != keyFileMode || st.Size != int64(expectedSize) {
		return nil, errors.New("stored credential key file ownership, mode, or size is unsafe")
	}
	data := make([]byte, expectedSize)
	n := 0
	for n < len(data) {
		read, err := unix.Read(fd, data[n:])
		if err != nil { clear(data); return nil, err }
		if read == 0 { clear(data); return nil, io.ErrUnexpectedEOF }
		n += read
	}
	return data, nil
}

func (s *LinuxFileStore) writeAtomic(name string, data []byte) error {
	random := make([]byte, 8)
	if _, err := io.ReadFull(rand.Reader, random); err != nil { return err }
	tmp := ".tmp-"+hex.EncodeToString(random)
	fd, err := unix.Openat(s.dirFD, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, keyFileMode)
	if err != nil { return err }
	keep := false
	defer func() { _ = unix.Close(fd); if !keep { _ = unix.Unlinkat(s.dirFD, tmp, 0) } }()
	if err := unix.Fchown(fd, s.expectedUID, -1); err != nil { return err }
	if err := unix.Fchmod(fd, keyFileMode); err != nil { return err }
	for written := 0; written < len(data); {
		n, err := unix.Write(fd, data[written:])
		if err != nil { return err }
		if n == 0 { return io.ErrShortWrite }
		written += n
	}
	if err := unix.Fsync(fd); err != nil { return err }
	if err := unix.Renameat(s.dirFD, tmp, s.dirFD, name); err != nil { return err }
	keep = true
	if err := unix.Fsync(s.dirFD); err != nil { return err }
	return nil
}

func validKeyID(id string) bool {
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" { return false }
	_, err := hex.DecodeString(id)
	return err == nil
}
