//go:build linux

package linux

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

var ErrPayloadBrokerTrustedFile = errors.New("payload broker trusted file is unsafe")

const maxPayloadBrokerTrustedFileBytes = 1 << 20

type FilePayloadBrokerHostSessionProvider struct {
	path     string
	ownerUID uint32
}

func NewFilePayloadBrokerHostSessionProvider(path string, ownerUID uint32) (*FilePayloadBrokerHostSessionProvider, error) {
	if !validAbsoluteCleanPath(path) {
		return nil, ErrPayloadBrokerTrustedFile
	}
	return &FilePayloadBrokerHostSessionProvider{path: path, ownerUID: ownerUID}, nil
}

func (p *FilePayloadBrokerHostSessionProvider) CurrentHostSessionID(ctx context.Context) (string, error) {
	if p == nil || ctx == nil {
		return "", ErrPayloadBrokerTrustedFile
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	data, err := readPayloadBrokerTrustedFile(p.path, p.ownerUID, 4096)
	if err != nil {
		return "", err
	}
	sessionID := strings.TrimSpace(string(data))
	if sessionID == "" || len(sessionID) > 128 || strings.ContainsAny(sessionID, " \t\r\n") {
		return "", ErrPayloadBrokerTrustedFile
	}
	return sessionID, nil
}

type payloadBrokerIdentityFile struct {
	Version    int                           `json:"version"`
	Identities []payloadBrokerIdentityRecord `json:"identities"`
}

type payloadBrokerAssignmentFile struct {
	Version    int                           `json:"version"`
	Identities []payloadBrokerIdentityRecord `json:"identities"`
}

type payloadBrokerIdentityRecord struct {
	InstanceID         string `json:"instance_id"`
	PluginID           string `json:"plugin_id"`
	PluginVersion      string `json:"plugin_version"`
	ArtifactSHA256     string `json:"artifact_sha256"`
	BootstrapUID       uint32 `json:"bootstrap_uid"`
	BootstrapGID       uint32 `json:"bootstrap_gid"`
	BootstrapSocketGID uint32 `json:"bootstrap_socket_gid"`
	PayloadUID         uint32 `json:"payload_uid"`
	PayloadGID         uint32 `json:"payload_gid"`
}

// FilePayloadBrokerIdentityProvider reads the root-owned identity map on every
// request. Updates therefore take effect without restarting the privileged
// broker, and no peer-supplied identity is trusted.
type FilePayloadBrokerIdentityProvider struct {
	path               string
	ownerUID           uint32
	bootstrapSocketGID uint32
}

func NewFilePayloadBrokerIdentityProvider(path string, ownerUID, bootstrapSocketGID uint32) (*FilePayloadBrokerIdentityProvider, error) {
	if !validAbsoluteCleanPath(path) || bootstrapSocketGID == 0 {
		return nil, ErrPayloadBrokerTrustedFile
	}
	return &FilePayloadBrokerIdentityProvider{path: path, ownerUID: ownerUID, bootstrapSocketGID: bootstrapSocketGID}, nil
}

func (p *FilePayloadBrokerIdentityProvider) ResolvePayloadBrokerIdentity(ctx context.Context, binding CgroupBinding) (PayloadBrokerIdentity, error) {
	if p == nil || ctx == nil || binding.Validate() != nil {
		return PayloadBrokerIdentity{}, ErrPayloadBrokerBinding
	}
	if err := ctx.Err(); err != nil {
		return PayloadBrokerIdentity{}, err
	}
	data, err := readPayloadBrokerTrustedFile(p.path, p.ownerUID, maxPayloadBrokerTrustedFileBytes)
	if err != nil {
		return PayloadBrokerIdentity{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var document payloadBrokerIdentityFile
	if err := decoder.Decode(&document); err != nil || document.Version != 1 {
		return PayloadBrokerIdentity{}, errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return PayloadBrokerIdentity{}, ErrPayloadBrokerTrustedFile
	}
	var found *payloadBrokerIdentityRecord
	seen := make(map[string]struct{}, len(document.Identities))
	for i := range document.Identities {
		record := &document.Identities[i]
		if strings.TrimSpace(record.InstanceID) == "" || len(record.InstanceID) > 128 {
			return PayloadBrokerIdentity{}, ErrPayloadBrokerTrustedFile
		}
		if _, exists := seen[record.InstanceID]; exists {
			return PayloadBrokerIdentity{}, ErrPayloadBrokerTrustedFile
		}
		seen[record.InstanceID] = struct{}{}
		if record.InstanceID == binding.Identity.InstanceID {
			found = record
		}
	}
	if found == nil || found.PluginID != string(binding.Identity.Artifact.PluginID) ||
		found.PluginVersion != binding.Identity.Artifact.PluginVersion ||
		found.ArtifactSHA256 != binding.Identity.Artifact.SHA256 ||
		found.BootstrapUID == 0 || found.BootstrapGID == 0 ||
		found.BootstrapSocketGID != p.bootstrapSocketGID || found.PayloadUID == 0 || found.PayloadGID == 0 || found.BootstrapUID == found.PayloadUID {
		return PayloadBrokerIdentity{}, ErrPayloadBrokerBinding
	}
	identity := PayloadBrokerIdentity{
		BootstrapUID: found.BootstrapUID, BootstrapGID: found.BootstrapGID,
		PayloadUID: found.PayloadUID, PayloadGID: found.PayloadGID,
	}
	if identity.Validate() != nil {
		return PayloadBrokerIdentity{}, ErrPayloadBrokerBinding
	}
	return identity, nil
}

func readPayloadBrokerTrustedFile(path string, ownerUID uint32, maxBytes int64) ([]byte, error) {
	if !validAbsoluteCleanPath(path) || maxBytes <= 0 {
		return nil, ErrPayloadBrokerTrustedFile
	}
	fd, err := openPayloadBrokerTrustedFile(path, ownerUID)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG ||
		stat.Uid != ownerUID || stat.Nlink != 1 || stat.Mode&0177 != 0 || stat.Mode&0400 == 0 {
		return nil, errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	return data, nil
}

func openPayloadBrokerTrustedFile(filePath string, ownerUID uint32) (int, error) {
	if !validAbsoluteCleanPath(filePath) {
		return -1, ErrPayloadBrokerTrustedFile
	}
	parentPath := filePath[:strings.LastIndex(filePath, "/")]
	if parentPath == "" {
		parentPath = "/"
	}
	parentFD, err := openPayloadBrokerTrustedDirectory(parentPath, ownerUID)
	if err != nil {
		return -1, err
	}
	defer unix.Close(parentFD)
	name := filePath[strings.LastIndex(filePath, "/")+1:]
	fd, err := unix.Openat(parentFD, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return -1, errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	return fd, nil
}

func openPayloadBrokerTrustedDirectory(directoryPath string, ownerUID uint32) (int, error) {
	if !validAbsoluteCleanPath(directoryPath) {
		return -1, ErrPayloadBrokerTrustedFile
	}
	fd, err := unix.Open("/", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	if directoryPath == "/" {
		return fd, nil
	}
	for _, segment := range strings.Split(strings.TrimPrefix(directoryPath, "/"), "/") {
		nextFD, openErr := unix.Openat(fd, segment, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if openErr != nil {
			_ = unix.Close(fd)
			return -1, errors.Join(ErrPayloadBrokerTrustedFile, openErr)
		}
		var stat unix.Stat_t
		statErr := unix.Fstat(nextFD, &stat)
		if statErr != nil || stat.Mode&unix.S_IFMT != unix.S_IFDIR ||
			(stat.Uid != 0 && stat.Uid != ownerUID) ||
			(stat.Mode&0022 != 0 && !(stat.Uid == 0 && stat.Mode&01000 != 0)) {
			_ = unix.Close(nextFD)
			_ = unix.Close(fd)
			return -1, errors.Join(ErrPayloadBrokerTrustedFile, statErr)
		}
		_ = unix.Close(fd)
		fd = nextFD
	}
	return fd, nil
}

var _ PayloadBrokerHostSessionProvider = (*FilePayloadBrokerHostSessionProvider)(nil)
var _ PayloadBrokerIdentityProvider = (*FilePayloadBrokerIdentityProvider)(nil)
