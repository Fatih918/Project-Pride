//go:build linux

// Package linuxidentity provisions the OS identities consumed by the
// privileged Linux payload broker. Callers must supply only verified,
// installed runtime identities from the Host's trusted installation state.
package linuxidentity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

var (
	ErrProvisioning = errors.New("Linux payload broker identity provisioning failed")
	ErrInvalidInput = errors.New("invalid verified runtime identity input")
)

const (
	defaultBootstrapGroup = "pride-bootstrap"
	defaultNoLoginShell   = "/usr/sbin/nologin"
	defaultHome           = "/nonexistent"
)

type CommandRunner interface {
	Run(context.Context, string, ...string) ([]byte, error)
}

type RuntimeIdentity struct {
	InstanceID     string
	PluginID       string
	PluginVersion  string
	ArtifactSHA256 string
}

type ProvisionedIdentity struct {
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

type assignmentDocument struct {
	Version    int                   `json:"version"`
	Identities []ProvisionedIdentity `json:"identities"`
}

type Provisioner struct {
	mu              sync.Mutex
	runner          CommandRunner
	assignmentPath  string
	bootstrapGroup  string
	bootstrapGID    uint32
	noLoginShell    string
	homeDirectory   string
	writeAssignment func(string, []byte) error
}

func NewProvisioner(runner CommandRunner, assignmentPath string) (*Provisioner, error) {
	if runner == nil || !absoluteCleanPath(assignmentPath) {
		return nil, ErrProvisioning
	}
	return &Provisioner{
		runner: runner, assignmentPath: assignmentPath,
		bootstrapGroup: defaultBootstrapGroup, noLoginShell: defaultNoLoginShell,
		homeDirectory: defaultHome, writeAssignment: writeRootOwnedAssignmentFile,
	}, nil
}

// Provision is idempotent. It creates one unprivileged Bootstrap account and
// one distinct unprivileged Payload account per verified runtime. The
// Bootstrap account is a member of the shared socket-access group. Its
// private primary GID is published for SO_PEERCRED authentication; the shared
// socket group GID is published separately for broker socket validation.
// Accounts created before a later failure are retained (never opportunistically
// deleted); without a published assignment they confer no broker authority.
func (p *Provisioner) Provision(ctx context.Context, runtimes []RuntimeIdentity) ([]ProvisionedIdentity, error) {
	if p == nil || p.runner == nil || ctx == nil {
		return nil, ErrProvisioning
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateRuntimes(runtimes); err != nil {
		return nil, err
	}
	allowedBootstrapUsers := make(map[string]struct{}, len(runtimes))
	for _, runtime := range runtimes {
		bootstrapName, _ := accountNames(runtime.InstanceID)
		allowedBootstrapUsers[bootstrapName] = struct{}{}
	}
	bootstrapGID, err := p.ensureGroup(ctx, p.bootstrapGroup, allowedBootstrapUsers)
	if err != nil {
		return nil, err
	}
	result := make([]ProvisionedIdentity, 0, len(runtimes))
	seenUIDs := make(map[uint32]struct{}, len(runtimes)*2)
	for _, runtime := range runtimes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		bootstrapName, payloadName := accountNames(runtime.InstanceID)
		bootstrap, err := p.ensureUser(ctx, bootstrapName, true)
		if err != nil {
			return nil, err
		}
		payload, err := p.ensureUser(ctx, payloadName, false)
		if err != nil {
			return nil, err
		}
		if bootstrap.uid == payload.uid || bootstrap.gid == 0 || payload.gid == 0 {
			return nil, ErrProvisioning
		}
		for _, uid := range []uint32{bootstrap.uid, payload.uid} {
			if _, exists := seenUIDs[uid]; exists {
				return nil, fmt.Errorf("%w: OS account UID collision", ErrProvisioning)
			}
			seenUIDs[uid] = struct{}{}
		}
		result = append(result, ProvisionedIdentity{
			InstanceID: runtime.InstanceID, PluginID: runtime.PluginID,
			PluginVersion: runtime.PluginVersion, ArtifactSHA256: strings.ToLower(runtime.ArtifactSHA256),
			BootstrapUID: bootstrap.uid, BootstrapGID: bootstrap.gid,
			BootstrapSocketGID: bootstrapGID,
			PayloadUID:         payload.uid, PayloadGID: payload.gid,
		})
	}
	document := assignmentDocument{Version: 2, Identities: result}
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return nil, errors.Join(ErrProvisioning, err)
	}
	encoded = append(encoded, '\n')
	if p.writeAssignment == nil {
		return nil, ErrProvisioning
	}
	if err := p.writeAssignment(p.assignmentPath, encoded); err != nil {
		return nil, errors.Join(ErrProvisioning, err)
	}
	p.bootstrapGID = bootstrapGID
	return result, nil
}

func (p *Provisioner) BootstrapGroupGID() (uint32, error) {
	if p == nil {
		return 0, ErrProvisioning
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bootstrapGID == 0 {
		return 0, ErrProvisioning
	}
	return p.bootstrapGID, nil
}

type account struct {
	uid uint32
	gid uint32
}

func (p *Provisioner) ensureGroup(ctx context.Context, name string, allowedMembers map[string]struct{}) (uint32, error) {
	output, err := p.runner.Run(ctx, "getent", "-s", "files", "group", name)
	if err != nil {
		if _, addErr := p.runner.Run(ctx, "groupadd", "--system", name); addErr != nil {
			return 0, errors.Join(ErrProvisioning, addErr)
		}
		output, err = p.runner.Run(ctx, "getent", "-s", "files", "group", name)
	}
	if err != nil {
		return 0, errors.Join(ErrProvisioning, err)
	}
	fields := strings.Split(strings.TrimSpace(string(output)), ":")
	if len(fields) != 4 || fields[0] != name {
		return 0, ErrProvisioning
	}
	for _, member := range strings.Split(strings.TrimSpace(fields[3]), ",") {
		if member == "" {
			continue
		}
		if _, allowed := allowedMembers[member]; allowed {
			continue
		}
		// A Bootstrap account that is absent from the authoritative runtime
		// inventory has already lost its runtime identity. Revoke only its
		// broker socket-group membership; retain the OS account for explicit,
		// reference-aware uninstall handling.
		if !isBootstrapAccountName(member) {
			return 0, ErrProvisioning
		}
		if _, err := p.ensureUser(ctx, member, true); err != nil {
			return 0, err
		}
		if _, err := p.runner.Run(ctx, "gpasswd", "-d", member, name); err != nil {
			return 0, errors.Join(ErrProvisioning, err)
		}
		verifiedGroup, verifyErr := p.runner.Run(ctx, "getent", "-s", "files", "group", name)
		if verifyErr != nil {
			return 0, errors.Join(ErrProvisioning, verifyErr)
		}
		verifiedFields := strings.Split(strings.TrimSpace(string(verifiedGroup)), ":")
		if len(verifiedFields) != 4 || verifiedFields[0] != name {
			return 0, ErrProvisioning
		}
		for _, remaining := range strings.Split(strings.TrimSpace(verifiedFields[3]), ",") {
			if remaining == member {
				return 0, ErrProvisioning
			}
		}
	}
	gid, err := strconv.ParseUint(fields[2], 10, 32)
	if err != nil || gid == 0 {
		return 0, errors.Join(ErrProvisioning, err)
	}
	return uint32(gid), nil
}

func (p *Provisioner) ensureUser(ctx context.Context, name string, bootstrap bool) (account, error) {
	output, err := p.runner.Run(ctx, "getent", "-s", "files", "passwd", name)
	if err != nil {
		args := []string{"--system", "--no-create-home", "--home-dir", p.homeDirectory,
			"--shell", p.noLoginShell, "--user-group"}
		if bootstrap {
			args = append(args, "--groups", p.bootstrapGroup)
		}
		args = append(args, name)
		if _, addErr := p.runner.Run(ctx, "useradd", args...); addErr != nil {
			return account{}, errors.Join(ErrProvisioning, addErr)
		}
		output, err = p.runner.Run(ctx, "getent", "-s", "files", "passwd", name)
	}
	if err != nil {
		return account{}, errors.Join(ErrProvisioning, err)
	}
	fields := strings.Split(strings.TrimSpace(string(output)), ":")
	if len(fields) != 7 || fields[0] != name || fields[5] != p.homeDirectory || fields[6] != p.noLoginShell {
		return account{}, ErrProvisioning
	}
	uid, uidErr := strconv.ParseUint(fields[2], 10, 32)
	gid, gidErr := strconv.ParseUint(fields[3], 10, 32)
	if uidErr != nil || gidErr != nil || uid == 0 || gid == 0 {
		return account{}, errors.Join(ErrProvisioning, uidErr, gidErr)
	}
	privateGroup, groupErr := p.runner.Run(ctx, "getent", "-s", "files", "group", name)
	if groupErr != nil {
		return account{}, errors.Join(ErrProvisioning, groupErr)
	}
	groupFields := strings.Split(strings.TrimSpace(string(privateGroup)), ":")
	if len(groupFields) != 4 || groupFields[0] != name || groupFields[2] != fields[3] {
		return account{}, ErrProvisioning
	}
	groups, groupErr := p.runner.Run(ctx, "id", "-nG", name)
	if groupErr != nil {
		return account{}, errors.Join(ErrProvisioning, groupErr)
	}
	expectedGroups := []string{name}
	if bootstrap {
		expectedGroups = append(expectedGroups, p.bootstrapGroup)
	}
	if !hasExactWords(string(groups), expectedGroups) {
		return account{}, fmt.Errorf("%w: account %q has unexpected supplementary group membership", ErrProvisioning, name)
	}
	return account{uid: uint32(uid), gid: uint32(gid)}, nil
}

func validateRuntimes(runtimes []RuntimeIdentity) error {
	seen := make(map[string]struct{}, len(runtimes))
	seenAccounts := make(map[string]struct{}, len(runtimes)*2)
	for _, runtime := range runtimes {
		if strings.TrimSpace(runtime.InstanceID) == "" || len(runtime.InstanceID) > 128 ||
			strings.TrimSpace(runtime.PluginID) == "" || len(runtime.PluginID) > 256 ||
			strings.TrimSpace(runtime.PluginVersion) == "" || len(runtime.PluginVersion) > 128 ||
			len(runtime.ArtifactSHA256) != 64 {
			return ErrInvalidInput
		}
		if _, err := hex.DecodeString(runtime.ArtifactSHA256); err != nil {
			return ErrInvalidInput
		}
		if _, exists := seen[runtime.InstanceID]; exists {
			return ErrInvalidInput
		}
		seen[runtime.InstanceID] = struct{}{}
		bootstrapName, payloadName := accountNames(runtime.InstanceID)
		if _, exists := seenAccounts[bootstrapName]; exists {
			return ErrInvalidInput
		}
		if _, exists := seenAccounts[payloadName]; exists {
			return ErrInvalidInput
		}
		seenAccounts[bootstrapName] = struct{}{}
		seenAccounts[payloadName] = struct{}{}
	}
	return nil
}

func isBootstrapAccountName(name string) bool {
	if !strings.HasPrefix(name, "pride-b-") || len(name) != len("pride-b-")+16 {
		return false
	}
	for _, char := range strings.TrimPrefix(name, "pride-b-") {
		if !(char >= '0' && char <= '9') && !(char >= 'a' && char <= 'f') {
			return false
		}
	}
	return true
}

func accountNames(instanceID string) (string, string) {
	sum := sha256.Sum256([]byte(instanceID))
	suffix := hex.EncodeToString(sum[:8])
	return "pride-b-" + suffix, "pride-p-" + suffix
}

func hasExactWords(value string, expected []string) bool {
	actual := strings.Fields(value)
	if len(actual) != len(expected) {
		return false
	}
	set := make(map[string]struct{}, len(expected))
	for _, item := range expected {
		if item == "" {
			return false
		}
		if _, exists := set[item]; exists {
			return false
		}
		set[item] = struct{}{}
	}
	for _, item := range actual {
		if _, exists := set[item]; !exists {
			return false
		}
		delete(set, item)
	}
	return len(set) == 0
}

func absoluteCleanPath(value string) bool {
	if value == "" || value[0] != '/' || strings.Contains(value, "//") ||
		strings.Contains(value, "/../") || strings.HasSuffix(value, "/..") ||
		strings.Contains(value, "/./") || strings.HasSuffix(value, "/.") {
		return false
	}
	return true
}

// writeRootOwnedAssignmentFile uses descriptor-relative traversal and atomic
// replacement. Parent directories must be root-owned and not writable by
// group/other (except root-owned sticky ancestors such as /tmp).
func writeRootOwnedAssignmentFile(filePath string, data []byte) error {
	if !absoluteCleanPath(filePath) || len(data) == 0 {
		return ErrProvisioning
	}
	parentPath := filePath[:strings.LastIndex(filePath, "/")]
	if parentPath == "" {
		parentPath = "/"
	}
	name := filePath[strings.LastIndex(filePath, "/")+1:]
	if name == "" || name == "." || name == ".." {
		return ErrProvisioning
	}
	parentFD, err := openRootDirectory(parentPath)
	if err != nil {
		return err
	}
	defer unix.Close(parentFD)
	var entropy [12]byte
	if _, err := unix.Getrandom(entropy[:], 0); err != nil {
		return errors.Join(ErrProvisioning, err)
	}
	tempName := "." + name + ".tmp-" + hex.EncodeToString(entropy[:])
	fd, err := unix.Openat(parentFD, tempName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return errors.Join(ErrProvisioning, err)
	}
	tempExists := true
	defer func() {
		_ = unix.Close(fd)
		if tempExists {
			_ = unix.Unlinkat(parentFD, tempName, 0)
		}
	}()
	if err := unix.Fchown(fd, 0, 0); err != nil {
		return errors.Join(ErrProvisioning, err)
	}
	if err := unix.Fchmod(fd, 0600); err != nil {
		return errors.Join(ErrProvisioning, err)
	}
	for len(data) > 0 {
		n, writeErr := unix.Write(fd, data)
		if writeErr != nil || n == 0 {
			return errors.Join(ErrProvisioning, writeErr)
		}
		data = data[n:]
	}
	if err := unix.Fsync(fd); err != nil {
		return errors.Join(ErrProvisioning, err)
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG ||
		stat.Uid != 0 || stat.Nlink != 1 || stat.Mode&0777 != 0600 {
		return errors.Join(ErrProvisioning, err)
	}
	if err := unix.Renameat(parentFD, tempName, parentFD, name); err != nil {
		return errors.Join(ErrProvisioning, err)
	}
	tempExists = false
	dirFD, err := unix.Openat(parentFD, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return errors.Join(ErrProvisioning, err)
	}
	defer unix.Close(dirFD)
	if err := unix.Fsync(dirFD); err != nil {
		return errors.Join(ErrProvisioning, err)
	}
	return nil
}

func openRootDirectory(directory string) (int, error) {
	fd, err := unix.Open("/", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, errors.Join(ErrProvisioning, err)
	}
	if directory == "/" {
		return fd, nil
	}
	for _, component := range strings.Split(strings.TrimPrefix(directory, "/"), "/") {
		next, openErr := unix.Openat(fd, component, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if openErr != nil {
			_ = unix.Close(fd)
			return -1, errors.Join(ErrProvisioning, openErr)
		}
		var stat unix.Stat_t
		statErr := unix.Fstat(next, &stat)
		if statErr != nil || stat.Mode&unix.S_IFMT != unix.S_IFDIR || stat.Uid != 0 ||
			(stat.Mode&0022 != 0 && !(stat.Mode&01000 != 0)) {
			_ = unix.Close(next)
			_ = unix.Close(fd)
			return -1, errors.Join(ErrProvisioning, statErr)
		}
		_ = unix.Close(fd)
		fd = next
	}
	return fd, nil
}
