//go:build linux

package linux

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

var ErrPayloadBrokerHostState = errors.New("payload broker Host state publication failed")

// PayloadBrokerHostStatePublisher projects durable READY runtime bindings and
// installer-provisioned numeric identities into the broker's root-owned files.
// The assignment file is input; identityFile is generated output.
type PayloadBrokerHostStatePublisher struct {
	bindings       CgroupBindingLister
	sessionFile    string
	identityFile   string
	assignmentFile string
	ownerUID       uint32
}

type PayloadBrokerHostStatePublication struct {
	HostSessionID    string
	PublishedRuntime int
}

func NewPayloadBrokerHostStatePublisher(
	bindings CgroupBindingLister,
	sessionFile, identityFile, assignmentFile string,
	ownerUID uint32,
) (*PayloadBrokerHostStatePublisher, error) {
	if bindings == nil || !validAbsoluteCleanPath(sessionFile) ||
		!validAbsoluteCleanPath(identityFile) || !validAbsoluteCleanPath(assignmentFile) ||
		sessionFile == identityFile || sessionFile == assignmentFile || identityFile == assignmentFile {
		return nil, ErrPayloadBrokerHostState
	}
	return &PayloadBrokerHostStatePublisher{
		bindings: bindings, sessionFile: sessionFile, identityFile: identityFile,
		assignmentFile: assignmentFile, ownerUID: ownerUID,
	}, nil
}

// NewPayloadBrokerHostSessionID creates an unpredictable per-process Host
// session identifier. The caller must pass this exact value to every
// CgroupProvisionRequest created during the Host session.
func NewPayloadBrokerHostSessionID() (string, error) {
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", errors.Join(ErrPayloadBrokerHostState, err)
	}
	return "hs_" + hex.EncodeToString(entropy[:]), nil
}

// Publish writes the filtered identity map first and the session identifier
// last. A broker therefore sees either the previous session or the new
// session; it never observes a new session identifier paired with an
// identity map that has not yet been published.
func (p *PayloadBrokerHostStatePublisher) Publish(
	ctx context.Context,
	hostSessionID string,
) (PayloadBrokerHostStatePublication, error) {
	if p == nil || p.bindings == nil || ctx == nil ||
		strings.TrimSpace(hostSessionID) == "" || len(hostSessionID) > 128 ||
		strings.ContainsAny(hostSessionID, " \t\r\n") {
		return PayloadBrokerHostStatePublication{}, ErrPayloadBrokerHostState
	}
	if err := ctx.Err(); err != nil {
		return PayloadBrokerHostStatePublication{}, err
	}
	assignmentData, err := readPayloadBrokerTrustedFile(p.assignmentFile, p.ownerUID, maxPayloadBrokerTrustedFileBytes)
	if err != nil {
		return PayloadBrokerHostStatePublication{}, errors.Join(ErrPayloadBrokerHostState, err)
	}
	assignments, err := decodePayloadBrokerIdentityAssignments(assignmentData)
	if err != nil {
		return PayloadBrokerHostStatePublication{}, err
	}
	bindings, err := p.bindings.ListLatest(ctx)
	if err != nil {
		return PayloadBrokerHostStatePublication{}, errors.Join(ErrPayloadBrokerHostState, err)
	}
	byInstance := make(map[string]payloadBrokerIdentityRecord, len(assignments))
	for _, assignment := range assignments {
		byInstance[assignment.InstanceID] = assignment
	}
	published := make([]payloadBrokerIdentityRecord, 0, len(bindings))
	seen := make(map[string]struct{}, len(bindings))
	for _, binding := range bindings {
		if err := ctx.Err(); err != nil {
			return PayloadBrokerHostStatePublication{}, err
		}
		if binding.Validate() != nil {
			return PayloadBrokerHostStatePublication{}, ErrPayloadBrokerHostState
		}
		if binding.State != CgroupBindingReady || binding.Removed ||
			binding.DeploymentMode != DeploymentSystemdService || binding.HostSessionID != hostSessionID {
			continue
		}
		instanceID := binding.Identity.InstanceID
		if _, exists := seen[instanceID]; exists {
			return PayloadBrokerHostStatePublication{}, ErrPayloadBrokerHostState
		}
		seen[instanceID] = struct{}{}
		assignment, ok := byInstance[instanceID]
		if !ok || assignment.PluginID != string(binding.Identity.Artifact.PluginID) ||
			assignment.PluginVersion != binding.Identity.Artifact.PluginVersion ||
			assignment.ArtifactSHA256 != binding.Identity.Artifact.SHA256 {
			return PayloadBrokerHostStatePublication{}, fmt.Errorf("%w: READY runtime %q has no exact installer identity assignment", ErrPayloadBrokerHostState, instanceID)
		}
		published = append(published, assignment)
	}
	sort.Slice(published, func(i, j int) bool { return published[i].InstanceID < published[j].InstanceID })
	document := payloadBrokerIdentityFile{Version: 1, Identities: published}
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return PayloadBrokerHostStatePublication{}, errors.Join(ErrPayloadBrokerHostState, err)
	}
	encoded = append(encoded, '\n')
	if err := ctx.Err(); err != nil {
		return PayloadBrokerHostStatePublication{}, err
	}
	if err := writePayloadBrokerTrustedFileAtomic(p.identityFile, p.ownerUID, encoded); err != nil {
		return PayloadBrokerHostStatePublication{}, errors.Join(ErrPayloadBrokerHostState, err)
	}
	if err := ctx.Err(); err != nil {
		return PayloadBrokerHostStatePublication{}, err
	}
	if err := writePayloadBrokerTrustedFileAtomic(p.sessionFile, p.ownerUID, []byte(hostSessionID+"\n")); err != nil {
		return PayloadBrokerHostStatePublication{}, errors.Join(ErrPayloadBrokerHostState, err)
	}
	return PayloadBrokerHostStatePublication{HostSessionID: hostSessionID, PublishedRuntime: len(published)}, nil
}

func decodePayloadBrokerIdentityAssignments(data []byte) ([]payloadBrokerIdentityRecord, error) {
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var document payloadBrokerAssignmentFile
	if err := decoder.Decode(&document); err != nil || document.Version != 2 {
		return nil, errors.Join(ErrPayloadBrokerHostState, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, ErrPayloadBrokerHostState
	}
	seen := make(map[string]struct{}, len(document.Identities))
	for _, record := range document.Identities {
		if strings.TrimSpace(record.InstanceID) == "" || len(record.InstanceID) > 128 ||
			strings.TrimSpace(record.PluginID) == "" || strings.TrimSpace(record.PluginVersion) == "" ||
			len(record.PluginVersion) > 128 || len(record.ArtifactSHA256) != 64 ||
			record.BootstrapUID == 0 || record.BootstrapGID == 0 ||
			record.BootstrapSocketGID == 0 || record.PayloadUID == 0 || record.PayloadGID == 0 ||
			record.BootstrapUID == record.PayloadUID {
			return nil, ErrPayloadBrokerHostState
		}
		if _, err := hex.DecodeString(record.ArtifactSHA256); err != nil {
			return nil, ErrPayloadBrokerHostState
		}
		if _, exists := seen[record.InstanceID]; exists {
			return nil, ErrPayloadBrokerHostState
		}
		seen[record.InstanceID] = struct{}{}
	}
	return document.Identities, nil
}

func writePayloadBrokerTrustedFileAtomic(filePath string, ownerUID uint32, data []byte) error {
	if !validAbsoluteCleanPath(filePath) || len(data) == 0 {
		return ErrPayloadBrokerTrustedFile
	}
	parentPath := filePath[:strings.LastIndex(filePath, "/")]
	if parentPath == "" {
		parentPath = "/"
	}
	name := filePath[strings.LastIndex(filePath, "/")+1:]
	if name == "" || name == "." || name == ".." {
		return ErrPayloadBrokerTrustedFile
	}
	parentFD, err := openPayloadBrokerTrustedDirectory(parentPath, ownerUID)
	if err != nil {
		return err
	}
	defer unix.Close(parentFD)
	syncFD, err := unix.Openat(parentFD, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	defer unix.Close(syncFD)

	var entropy [12]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return err
	}
	tempName := "." + name + ".tmp-" + hex.EncodeToString(entropy[:])
	fd, err := unix.Openat(parentFD, tempName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	tempExists := true
	defer func() {
		_ = unix.Close(fd)
		if tempExists {
			_ = unix.Unlinkat(parentFD, tempName, 0)
		}
	}()
	var initialStat unix.Stat_t
	if err := unix.Fstat(fd, &initialStat); err != nil {
		return errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	if initialStat.Uid != ownerUID {
		if err := unix.Fchown(fd, int(ownerUID), -1); err != nil {
			return errors.Join(ErrPayloadBrokerTrustedFile, err)
		}
	}
	if err := unix.Fchmod(fd, 0600); err != nil {
		return errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	for len(data) > 0 {
		n, writeErr := unix.Write(fd, data)
		if writeErr != nil {
			return errors.Join(ErrPayloadBrokerTrustedFile, writeErr)
		}
		if n == 0 {
			return ErrPayloadBrokerTrustedFile
		}
		data = data[n:]
	}
	if err := unix.Fsync(fd); err != nil {
		return errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG ||
		stat.Uid != ownerUID || stat.Nlink != 1 || stat.Mode&0777 != 0600 {
		return errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	if err := unix.Renameat(parentFD, tempName, parentFD, name); err != nil {
		return errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	tempExists = false
	if err := unix.Fsync(syncFD); err != nil {
		return errors.Join(ErrPayloadBrokerTrustedFile, err)
	}
	return nil
}
