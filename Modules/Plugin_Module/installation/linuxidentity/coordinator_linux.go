//go:build linux

package linuxidentity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"

	"pride-plugin-module/installation"
	"pride-plugin-module/lifecycle"
	"pride-plugin-module/startup"
)

var (
	ErrLifecycleCoordinator = errors.New("Linux identity installation lifecycle coordination failed")
	ErrInstallationLock     = errors.New("Linux identity installation lock failed")
)

const maxBrokerConfigBytes = 64 * 1024

// RuntimeInventory must be backed by Host-owned lifecycle persistence.
// The SQLite LifecycleRepository implements this interface; its
// ListRuntimeIdentities method verifies each runtime digest against the
// immutable installed-version record before returning it.
type RuntimeInventory interface {
	ListRuntimeIdentities(context.Context) ([]lifecycle.RuntimeIdentity, error)
}

// BrokerConfigUpdater changes only the trusted broker's Bootstrap socket GID.
// Implementations must preserve the other validated broker settings and use
// atomic, root-owned replacement.
type BrokerConfigUpdater interface {
	SetBootstrapGID(context.Context, uint32) error
}

type InstallationLifecycleCoordinator struct {
	inventory   RuntimeInventory
	lock        installation.OperationLock
	provisioner *Provisioner
	broker      BrokerConfigUpdater
}

func NewInstallationLifecycleCoordinator(
	inventory RuntimeInventory,
	lock installation.OperationLock,
	provisioner *Provisioner,
	broker BrokerConfigUpdater,
) (*InstallationLifecycleCoordinator, error) {
	if inventory == nil || lock == nil || provisioner == nil || broker == nil {
		return nil, ErrLifecycleCoordinator
	}
	return &InstallationLifecycleCoordinator{
		inventory: inventory, lock: lock, provisioner: provisioner, broker: broker,
	}, nil
}

// Reconcile obtains the installation lock, reads only verified persisted
// runtime identities, provisions their OS accounts and assignment snapshot,
// then synchronizes the broker's Bootstrap socket GID. It never deletes
// accounts. If broker configuration publication fails after assignment
// publication, the broker's stale GID causes requests to fail closed.
func (c *InstallationLifecycleCoordinator) Reconcile(ctx context.Context) (identities []ProvisionedIdentity, resultErr error) {
	if c == nil || c.inventory == nil || c.lock == nil || c.provisioner == nil || c.broker == nil || ctx == nil {
		return nil, ErrLifecycleCoordinator
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	release, err := c.lock.Acquire(ctx)
	if err != nil {
		return nil, errors.Join(ErrInstallationLock, err)
	}
	if release == nil {
		return nil, ErrInstallationLock
	}
	defer func() {
		if err := release(); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("%w: release installation lock: %v", ErrInstallationLock, err))
		}
	}()

	runtimeIdentities, err := c.inventory.ListRuntimeIdentities(ctx)
	if err != nil {
		return nil, errors.Join(ErrLifecycleCoordinator, err)
	}
	if len(runtimeIdentities) > lifecycle.MaxRuntimeInstancesPerStartup {
		return nil, ErrInvalidInput
	}
	provisioningInput := make([]RuntimeIdentity, 0, len(runtimeIdentities))
	for _, identity := range runtimeIdentities {
		if err := identity.Validate(); err != nil {
			return nil, errors.Join(ErrInvalidInput, err)
		}
		provisioningInput = append(provisioningInput, RuntimeIdentity{
			InstanceID:     identity.InstanceID,
			PluginID:       string(identity.Artifact.PluginID),
			PluginVersion:  identity.Artifact.PluginVersion,
			ArtifactSHA256: identity.Artifact.SHA256,
		})
	}
	identities, err = c.provisioner.Provision(ctx, provisioningInput)
	if err != nil {
		return nil, errors.Join(ErrLifecycleCoordinator, err)
	}
	bootstrapGID, err := c.provisioner.BootstrapGroupGID()
	if err != nil || bootstrapGID == 0 {
		return nil, errors.Join(ErrLifecycleCoordinator, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.broker.SetBootstrapGID(ctx, bootstrapGID); err != nil {
		return nil, errors.Join(ErrLifecycleCoordinator, err)
	}
	return identities, nil
}

// ReconcileForStartup adapts identity provisioning to the Host startup
// pipeline. It deliberately discards the inventory result: startup needs only
// an all-or-nothing guarantee that OS identities, assignment snapshot, and
// broker socket GID have been reconciled before a fresh Host session is
// published.
func (c *InstallationLifecycleCoordinator) ReconcileForStartup(ctx context.Context) error {
	_, err := c.Reconcile(ctx)
	return err
}

// RecoveryFileInstallationLock adapts the existing cross-process advisory
// lock implementation for a dedicated installer lock path. Do not reuse the
// Host's process-lifetime startup recovery lock path.
type RecoveryFileInstallationLock struct {
	Path string
}

func (l RecoveryFileInstallationLock) Acquire(ctx context.Context) (func() error, error) {
	if ctx == nil || os.Geteuid() != 0 || !filepath.IsAbs(l.Path) || filepath.Clean(l.Path) != l.Path {
		return nil, ErrInstallationLock
	}
	parentFD, err := openRootDirectory(filepath.Dir(l.Path))
	if err != nil {
		return nil, errors.Join(ErrInstallationLock, err)
	}
	_ = unix.Close(parentFD)
	lock, err := startup.AcquireRecoveryLock(ctx, l.Path)
	if err != nil {
		return nil, errors.Join(ErrInstallationLock, err)
	}
	var stat unix.Stat_t
	if err := unix.Lstat(l.Path, &stat); err != nil ||
		stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Uid != 0 ||
		stat.Nlink != 1 || stat.Mode&0777 != 0600 {
		_ = lock.Close()
		return nil, errors.Join(ErrInstallationLock, err)
	}
	return lock.Close, nil
}

type brokerConfigDocument struct {
	Version         int    `json:"version"`
	DatabasePath    string `json:"database_path"`
	CgroupRoot      string `json:"cgroup_root"`
	HostUnit        string `json:"host_unit"`
	IdentityFile    string `json:"identity_file"`
	HostSessionFile string `json:"host_session_file"`
	SocketPath      string `json:"socket_path"`
	BootstrapGID    uint32 `json:"bootstrap_gid"`
}

var brokerUnitNamePattern = regexp.MustCompile(`^[A-Za-z0-9:_.@-]+\.service$`)

// FileBrokerConfigUpdater securely reads a root-owned mode-0600 broker
// configuration and atomically replaces it after changing only bootstrap_gid.
type FileBrokerConfigUpdater struct {
	Path string
}

func (u FileBrokerConfigUpdater) SetBootstrapGID(ctx context.Context, gid uint32) error {
	if ctx == nil || gid == 0 || !absoluteCleanPath(u.Path) {
		return ErrLifecycleCoordinator
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := readRootOwnedBrokerConfig(u.Path)
	if err != nil {
		return errors.Join(ErrLifecycleCoordinator, err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var config brokerConfigDocument
	if err := decoder.Decode(&config); err != nil {
		return errors.Join(ErrLifecycleCoordinator, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ErrLifecycleCoordinator
	}
	if !config.validForUpdate() {
		return ErrLifecycleCoordinator
	}
	config.BootstrapGID = gid
	encoded, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return errors.Join(ErrLifecycleCoordinator, err)
	}
	encoded = append(encoded, '\n')
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := writeRootOwnedAssignmentFile(u.Path, encoded); err != nil {
		return errors.Join(ErrLifecycleCoordinator, err)
	}
	return nil
}

func (c brokerConfigDocument) validForUpdate() bool {
	return c.Version == 1 &&
		absoluteCleanPath(c.DatabasePath) && c.DatabasePath != "/" &&
		absoluteCleanPath(c.CgroupRoot) && c.CgroupRoot != "/" &&
		brokerUnitNamePattern.MatchString(c.HostUnit) &&
		absoluteCleanPath(c.IdentityFile) && c.IdentityFile != "/" &&
		absoluteCleanPath(c.HostSessionFile) && c.HostSessionFile != "/" &&
		absoluteCleanPath(c.SocketPath) && c.SocketPath != "/" && len(c.SocketPath) < 104
}

func readRootOwnedBrokerConfig(path string) ([]byte, error) {
	if !absoluteCleanPath(path) {
		return nil, ErrLifecycleCoordinator
	}
	parentPath := filepath.Dir(path)
	name := filepath.Base(path)
	parentFD, err := openRootDirectory(parentPath)
	if err != nil {
		return nil, err
	}
	defer unix.Close(parentFD)
	fd, err := unix.Openat(parentFD, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.Join(ErrLifecycleCoordinator, err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil ||
		stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Uid != 0 ||
		stat.Nlink != 1 || stat.Mode&0777 != 0600 {
		return nil, errors.Join(ErrLifecycleCoordinator, err)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBrokerConfigBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxBrokerConfigBytes {
		return nil, errors.Join(ErrLifecycleCoordinator, err)
	}
	return data, nil
}

var _ installation.OperationLock = RecoveryFileInstallationLock{}
var _ BrokerConfigUpdater = FileBrokerConfigUpdater{}
