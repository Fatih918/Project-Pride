//go:build linux

package linuxidentity

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
	registrysqlite "pride-plugin-module/registry/sqlite"
)

type coordinatorInventoryFake struct {
	identities []lifecycle.RuntimeIdentity
	err        error
	calls      *[]string
}

func (f coordinatorInventoryFake) ListRuntimeIdentities(context.Context) ([]lifecycle.RuntimeIdentity, error) {
	if f.calls != nil {
		*f.calls = append(*f.calls, "inventory")
	}
	return append([]lifecycle.RuntimeIdentity(nil), f.identities...), f.err
}

type coordinatorLockFake struct {
	acquireErr error
	releaseErr error
	calls      *[]string
}

func (f coordinatorLockFake) Acquire(context.Context) (func() error, error) {
	if f.calls != nil {
		*f.calls = append(*f.calls, "lock")
	}
	if f.acquireErr != nil {
		return nil, f.acquireErr
	}
	return func() error {
		if f.calls != nil {
			*f.calls = append(*f.calls, "unlock")
		}
		return f.releaseErr
	}, nil
}

type coordinatorBrokerFake struct {
	gid   uint32
	err   error
	calls *[]string
}

func (f *coordinatorBrokerFake) SetBootstrapGID(_ context.Context, gid uint32) error {
	if f.calls != nil {
		*f.calls = append(*f.calls, "broker-config")
	}
	f.gid = gid
	return f.err
}

func validLifecycleRuntimeIdentity() lifecycle.RuntimeIdentity {
	return lifecycle.RuntimeIdentity{
		InstanceID: "runtime-coordinator",
		Artifact: lifecycle.RuntimeArtifact{
			PluginID:      domain.PluginID("com.example.coordinator"),
			PluginVersion: "1.2.3",
			SHA256:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
	}
}

func TestInstallationLifecycleCoordinatorUsesVerifiedInventoryAndSerializesPublication(t *testing.T) {
	calls := []string{}
	runner := newFakeCommandRunner()
	provisioner, err := NewProvisioner(runner, "/etc/pride/payload-broker-identity-assignments.json")
	if err != nil {
		t.Fatal(err)
	}
	provisioner.writeAssignment = func(_ string, _ []byte) error {
		calls = append(calls, "assignment")
		return nil
	}
	broker := &coordinatorBrokerFake{calls: &calls}
	coordinator, err := NewInstallationLifecycleCoordinator(
		coordinatorInventoryFake{identities: []lifecycle.RuntimeIdentity{validLifecycleRuntimeIdentity()}, calls: &calls},
		coordinatorLockFake{calls: &calls},
		provisioner,
		broker,
	)
	if err != nil {
		t.Fatal(err)
	}

	identities, err := coordinator.Reconcile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(identities) != 1 || identities[0].InstanceID != "runtime-coordinator" {
		t.Fatalf("provisioned identities=%+v", identities)
	}
	gid, err := provisioner.BootstrapGroupGID()
	if err != nil {
		t.Fatal(err)
	}
	if broker.gid != gid || broker.gid == 0 {
		t.Fatalf("broker BootstrapGID=%d, provisioner GID=%d", broker.gid, gid)
	}
	want := []string{"lock", "inventory", "assignment", "broker-config", "unlock"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("lifecycle order=%v, want %v", calls, want)
	}
}

func TestInstallationLifecycleCoordinatorFailsClosedBeforeProvisioningOnInventoryError(t *testing.T) {
	calls := []string{}
	runner := newFakeCommandRunner()
	provisioner, _ := NewProvisioner(runner, "/etc/pride/assignments.json")
	writes := 0
	provisioner.writeAssignment = func(string, []byte) error { writes++; return nil }
	broker := &coordinatorBrokerFake{calls: &calls}
	coordinator, err := NewInstallationLifecycleCoordinator(
		coordinatorInventoryFake{err: errors.New("database unavailable"), calls: &calls},
		coordinatorLockFake{calls: &calls},
		provisioner,
		broker,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.Reconcile(context.Background()); !errors.Is(err, ErrLifecycleCoordinator) {
		t.Fatalf("Reconcile() error=%v, want coordinator error", err)
	}
	if writes != 0 || broker.gid != 0 || len(runner.users) != 0 {
		t.Fatalf("inventory failure changed OS authority: writes=%d brokerGID=%d users=%d", writes, broker.gid, len(runner.users))
	}
	if !reflect.DeepEqual(calls, []string{"lock", "inventory", "unlock"}) {
		t.Fatalf("calls=%v", calls)
	}
}

func TestInstallationLifecycleCoordinatorDoesNotPublishBrokerConfigWhenProvisioningFails(t *testing.T) {
	calls := []string{}
	runner := newFakeCommandRunner()
	provisioner, _ := NewProvisioner(runner, "/etc/pride/assignments.json")
	provisioner.writeAssignment = func(string, []byte) error { return errors.New("assignment storage unavailable") }
	broker := &coordinatorBrokerFake{calls: &calls}
	coordinator, err := NewInstallationLifecycleCoordinator(
		coordinatorInventoryFake{identities: []lifecycle.RuntimeIdentity{validLifecycleRuntimeIdentity()}, calls: &calls},
		coordinatorLockFake{calls: &calls},
		provisioner,
		broker,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.Reconcile(context.Background()); !errors.Is(err, ErrLifecycleCoordinator) {
		t.Fatalf("Reconcile() error=%v, want coordinator error", err)
	}
	if broker.gid != 0 {
		t.Fatalf("broker config updated before assignment publication: gid=%d", broker.gid)
	}
	if !reflect.DeepEqual(calls, []string{"lock", "inventory", "unlock"}) {
		t.Fatalf("calls=%v", calls)
	}
}

func TestInstallationLifecycleCoordinatorRetainsLockUntilBrokerConfigFailureReturns(t *testing.T) {
	calls := []string{}
	runner := newFakeCommandRunner()
	provisioner, _ := NewProvisioner(runner, "/etc/pride/assignments.json")
	provisioner.writeAssignment = func(string, []byte) error { calls = append(calls, "assignment"); return nil }
	broker := &coordinatorBrokerFake{err: errors.New("config read-only"), calls: &calls}
	coordinator, err := NewInstallationLifecycleCoordinator(
		coordinatorInventoryFake{identities: nil, calls: &calls},
		coordinatorLockFake{calls: &calls},
		provisioner,
		broker,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.Reconcile(context.Background()); !errors.Is(err, ErrLifecycleCoordinator) {
		t.Fatalf("Reconcile() error=%v, want coordinator error", err)
	}
	want := []string{"lock", "inventory", "assignment", "broker-config", "unlock"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("lifecycle order=%v, want %v", calls, want)
	}
}

func TestFileBrokerConfigUpdaterAtomicallySetsBootstrapGID(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root-owned config file metadata")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "payload-broker.json")
	original := `{
  "version": 1,
  "database_path": "/var/lib/pride/plugin-registry.sqlite",
  "cgroup_root": "/sys/fs/cgroup/pride",
  "host_unit": "pride-host.service",
  "identity_file": "/run/pride-host/identities.json",
  "host_session_file": "/run/pride-host/session-id",
  "socket_path": "/run/pride-payload-broker/broker.sock",
  "bootstrap_gid": 0
}
`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	updater := FileBrokerConfigUpdater{Path: path}
	if err := updater.SetBootstrapGID(context.Background(), 4567); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode=%#o, want 0600", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got brokerConfigDocument
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.BootstrapGID != 4567 || got.HostUnit != "pride-host.service" ||
		got.DatabasePath != "/var/lib/pride/plugin-registry.sqlite" {
		t.Fatalf("updated config=%+v", got)
	}
}

func TestFileBrokerConfigUpdaterRejectsSymlinkAndUnknownFields(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root-owned config file metadata")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target.json")
	content := `{"version":1,"database_path":"/db","cgroup_root":"/sys/fs/cgroup/pride","host_unit":"pride-host.service","identity_file":"/run/identity","host_session_file":"/run/session","socket_path":"/run/broker.sock","bootstrap_gid":1,"unexpected":true}`
	if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	updater := FileBrokerConfigUpdater{Path: target}
	if err := updater.SetBootstrapGID(context.Background(), 4567); !errors.Is(err, ErrLifecycleCoordinator) {
		t.Fatalf("unknown field error=%v", err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := (FileBrokerConfigUpdater{Path: link}).SetBootstrapGID(context.Background(), 4567); !errors.Is(err, ErrLifecycleCoordinator) {
		t.Fatalf("symlink config error=%v", err)
	}
}

var _ RuntimeInventory = (*registrysqlite.LifecycleRepository)(nil)

func TestInstallationLifecycleCoordinatorExposesFailClosedStartupAdapter(t *testing.T) {
	calls := []string{}
	runner := newFakeCommandRunner()
	provisioner, err := NewProvisioner(runner, "/etc/pride/payload-broker-identity-assignments.json")
	if err != nil {
		t.Fatal(err)
	}
	provisioner.writeAssignment = func(string, []byte) error {
		calls = append(calls, "assignment")
		return nil
	}
	broker := &coordinatorBrokerFake{calls: &calls}
	coordinator, err := NewInstallationLifecycleCoordinator(
		coordinatorInventoryFake{identities: []lifecycle.RuntimeIdentity{validLifecycleRuntimeIdentity()}, calls: &calls},
		coordinatorLockFake{calls: &calls}, provisioner, broker,
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := coordinator.ReconcileForStartup(context.Background()); err != nil {
		t.Fatalf("ReconcileForStartup: %v", err)
	}
	want := []string{"lock", "inventory", "assignment", "broker-config", "unlock"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("startup identity reconciliation order=%v want=%v", calls, want)
	}
}
