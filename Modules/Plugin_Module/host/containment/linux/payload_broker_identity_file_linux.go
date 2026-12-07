//go:build linux

package linux

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

type payloadBrokerIdentityRecord struct {
	InstanceID     string `json:"instance_id"`
	PluginID       string `json:"plugin_id"`
	PluginVersion  string `json:"plugin_version"`
	ArtifactSHA256 string `json:"artifact_sha256"`
	BootstrapUID   uint32 `json:"bootstrap_uid"`
	BootstrapGID   uint32 `json:"bootstrap_gid"`
	PayloadUID     uint32 `json:"payload_uid"`
	PayloadGID     uint32 `json:"payload_gid"`
}

// FilePayloadBrokerIdentityProvider reads the root-owned identity map on every
// request. Updates therefore take effect without restarting the privileged
// broker, and no peer-supplied identity is trusted.
type FilePayloadBrokerIdentityProvider struct {
	path         string
	ownerUID     uint32
	bootstrapGID uint32
}

func NewFilePayloadBrokerIdentityProvider(path string, ownerUID, bootstrapGID uint32) (*FilePayloadBrokerIdentityProvider, error) {
	if !validAbsoluteCleanPath(path) || bootstrapGID == 0 {
		return nil, ErrPayloadBrokerTrustedFile
	}
	return &FilePayloadBrokerIdentityProvider{path: path, ownerUID: ownerUID, bootstrapGID: bootstrapGID}, nil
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
	if err := decoder.Decode(&document); err != nil || document.Version != 1 || len(document.Identities) == 0 {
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
		found.BootstrapUID == 0 || found.BootstrapGID != p.bootstrapGID ||
		found.PayloadUID == 0 || found.PayloadGID == 0 || found.BootstrapUID == found.PayloadUID {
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
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG ||
		stat.Uid != ownerUID || stat.Nlink != 1 || stat.Mode&0077 != 0 {
		return nil, errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	if err := file.Close(); err != nil {
		return nil, fmt.Errorf("%w: close trusted file: %v", ErrPayloadBrokerTrustedFile, err)
	}
	return data, nil
}

var _ PayloadBrokerHostSessionProvider = (*FilePayloadBrokerHostSessionProvider)(nil)
var _ PayloadBrokerIdentityProvider = (*FilePayloadBrokerIdentityProvider)(nil)
