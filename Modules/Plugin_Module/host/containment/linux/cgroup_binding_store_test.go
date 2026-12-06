//go:build linux

package linux

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"pride-plugin-module/lifecycle"
)

type bindingTestSystemdReader struct {
	snapshot SystemdUnitSnapshot
	err      error
	calls    int
}

func (r *bindingTestSystemdReader) ReadUnit(_ context.Context, unit string) (SystemdUnitSnapshot, error) {
	r.calls++
	if r.err != nil {
		return SystemdUnitSnapshot{}, r.err
	}
	if r.snapshot.Name == "" {
		r.snapshot.Name = unit
	}
	return r.snapshot, nil
}

type bindingTestDesktopAuthority struct {
	err     error
	calls   int
	gotPath string
}

func (a *bindingTestDesktopAuthority) VerifyDesktopCgroupBinding(_ context.Context, b CgroupBinding, p string) error {
	a.calls++
	a.gotPath = p
	return a.err
}

func newTestBindingStore(t *testing.T) *SQLiteCgroupBindingStore {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	store, err := NewSQLiteCgroupBindingStore(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func validTestBinding(mode DeploymentMode) CgroupBinding {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	unit := ""
	if mode == DeploymentSystemdService {
		unit = "pride-host.service"
	}
	return CgroupBinding{
		Identity: lifecycle.RuntimeIdentity{InstanceID: "runtime-01", Artifact: lifecycle.RuntimeArtifact{
			PluginID: "example/plugin", PluginVersion: "1.0.0",
			SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		}},
		OperationID: "operation-01", HostSessionID: "host-session-01", Generation: 1, Revision: 1,
		DeploymentMode: mode, ManagerUnit: unit, RelativePath: "system.slice/pride-host.service/runtime-01/bootstrap",
		State: CgroupBindingReady, CreatedAt: now, UpdatedAt: now,
	}
}

func validTestStartRequest() lifecycle.RuntimeStartRequest {
	return lifecycle.RuntimeStartRequest{
		OperationID: "operation-01",
		Identity: lifecycle.RuntimeIdentity{InstanceID: "runtime-01", Artifact: lifecycle.RuntimeArtifact{
			PluginID: "example/plugin", PluginVersion: "1.0.0",
			SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		}},
		ConfigurationRef: "config-01", IsolationProfileRef: "isolation-01",
	}
}

func TestSQLiteCgroupBindingStorePersistsAndRevokesMonotonicGenerations(t *testing.T) {
	store := newTestBindingStore(t)
	ctx := context.Background()
	first := validTestBinding(DeploymentSystemdService)
	if err := store.Create(ctx, first); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetLatest(ctx, first.Identity.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if got != first {
		t.Fatalf("binding round trip mismatch: got %#v want %#v", got, first)
	}
	if err := store.Create(ctx, first); !errors.Is(err, ErrCgroupBindingConflict) {
		t.Fatalf("duplicate generation error=%v", err)
	}
	if err := store.Revoke(ctx, first.Identity.InstanceID, 1, 1); err != nil {
		t.Fatal(err)
	}
	got, err = store.GetLatest(ctx, first.Identity.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != CgroupBindingRevoked || got.Revision != 2 || got.Removed {
		t.Fatalf("revoked binding=%+v", got)
	}
	if err := store.MarkRemoved(ctx, first.Identity.InstanceID, 1, 2); err != nil {
		t.Fatalf("record cgroup removal: %v", err)
	}
	got, err = store.GetLatest(ctx, first.Identity.InstanceID)
	if err != nil || !got.Removed || got.Revision != 3 {
		t.Fatalf("removed binding=%+v err=%v", got, err)
	}
	second := first
	second.Generation = 2
	second.Revision = 1
	second.State = CgroupBindingReady
	second.RelativePath = "system.slice/pride-host.service/runtime-01-retry/bootstrap"
	second.CreatedAt = first.CreatedAt.Add(time.Minute)
	second.UpdatedAt = second.CreatedAt
	if err := store.Create(ctx, second); err != nil {
		t.Fatalf("create next generation: %v", err)
	}
	got, err = store.GetLatest(ctx, first.Identity.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Generation != 2 || got.State != CgroupBindingReady {
		t.Fatalf("latest binding=%+v", got)
	}
	if err := store.Revoke(ctx, first.Identity.InstanceID, 1, 1); !errors.Is(err, ErrCgroupBindingConflict) {
		t.Fatalf("stale revoke error=%v", err)
	}
}

func TestCgroupBindingRejectsTraversalAndModeConfusion(t *testing.T) {
	for _, bad := range []string{"/system.slice/runtime", "../runtime", "system.slice/../../etc", "system.slice//runtime", "system.slice/./runtime", "system.slice\\runtime"} {
		b := validTestBinding(DeploymentDesktop)
		b.RelativePath = bad
		if b.Validate() == nil {
			t.Errorf("accepted unsafe relative path %q", bad)
		}
	}
	b := validTestBinding(DeploymentDesktop)
	b.ManagerUnit = "pride-host.service"
	if b.Validate() == nil {
		t.Fatal("desktop binding accepted systemd unit")
	}
	b = validTestBinding(DeploymentSystemdService)
	b.ManagerUnit = ""
	if b.Validate() == nil {
		t.Fatal("systemd binding accepted missing manager unit")
	}
}

func TestSystemdResolverRequiresExactLiveManagerEvidence(t *testing.T) {
	store := newTestBindingStore(t)
	binding := validTestBinding(DeploymentSystemdService)
	if err := store.Create(context.Background(), binding); err != nil {
		t.Fatal(err)
	}
	reader := &bindingTestSystemdReader{snapshot: SystemdUnitSnapshot{
		Name: binding.ManagerUnit, ControlGroup: "/system.slice/pride-host.service", ActiveState: "active",
		Delegate: true, DelegateControllers: []string{"cpu", "memory", "pids", "io"},
	}}
	resolver, err := NewSQLiteBootstrapCgroupPathResolver(store, DeploymentSystemdService, "/sys/fs/cgroup", "host-session-01", reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := resolver.ResolveBootstrapCgroupPath(context.Background(), validTestStartRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := "/sys/fs/cgroup/system.slice/pride-host.service/runtime-01/bootstrap"
	if got != want {
		t.Fatalf("resolved path=%q want %q", got, want)
	}
	if reader.calls != 1 {
		t.Fatalf("systemd reads=%d want 1", reader.calls)
	}
}

func TestSystemdResolverRejectsStaleIdentityOperationAndManagerState(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*lifecycle.RuntimeStartRequest, *bindingTestSystemdReader)
	}{
		{"artifact", func(r *lifecycle.RuntimeStartRequest, _ *bindingTestSystemdReader) {
			r.Identity.Artifact.SHA256 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		}},
		{"operation", func(r *lifecycle.RuntimeStartRequest, _ *bindingTestSystemdReader) { r.OperationID = "other-operation" }},
		{"inactive-unit", func(_ *lifecycle.RuntimeStartRequest, m *bindingTestSystemdReader) {
			m.snapshot.ActiveState = "inactive"
		}},
		{"not-delegated", func(_ *lifecycle.RuntimeStartRequest, m *bindingTestSystemdReader) { m.snapshot.Delegate = false }},
		{"missing-controller", func(_ *lifecycle.RuntimeStartRequest, m *bindingTestSystemdReader) {
			m.snapshot.DelegateControllers = []string{"cpu", "memory", "pids"}
		}},
		{"wrong-unit-boundary", func(_ *lifecycle.RuntimeStartRequest, m *bindingTestSystemdReader) {
			m.snapshot.ControlGroup = "/user.slice"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestBindingStore(t)
			b := validTestBinding(DeploymentSystemdService)
			if err := store.Create(context.Background(), b); err != nil {
				t.Fatal(err)
			}
			reader := &bindingTestSystemdReader{snapshot: SystemdUnitSnapshot{Name: b.ManagerUnit, ControlGroup: "/system.slice/pride-host.service", ActiveState: "active", Delegate: true, DelegateControllers: []string{"cpu", "memory", "pids", "io"}}}
			resolver, err := NewSQLiteBootstrapCgroupPathResolver(store, DeploymentSystemdService, "/sys/fs/cgroup", "host-session-01", reader, nil)
			if err != nil {
				t.Fatal(err)
			}
			request := validTestStartRequest()
			tc.mutate(&request, reader)
			if _, err := resolver.ResolveBootstrapCgroupPath(context.Background(), request); !errors.Is(err, ErrCgroupBindingNotAuthorized) {
				t.Fatalf("resolve error=%v want fail closed", err)
			}
		})
	}
}

func TestDesktopResolverRequiresIndependentAuthority(t *testing.T) {
	store := newTestBindingStore(t)
	binding := validTestBinding(DeploymentDesktop)
	binding.RelativePath = "user.slice/pride-desktop/runtime-01/bootstrap"
	if err := store.Create(context.Background(), binding); err != nil {
		t.Fatal(err)
	}
	authority := &bindingTestDesktopAuthority{}
	resolver, err := NewSQLiteBootstrapCgroupPathResolver(store, DeploymentDesktop, "/sys/fs/cgroup", "host-session-01", nil, authority)
	if err != nil {
		t.Fatal(err)
	}
	got, err := resolver.ResolveBootstrapCgroupPath(context.Background(), validTestStartRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := "/sys/fs/cgroup/user.slice/pride-desktop/runtime-01/bootstrap"
	if got != want || authority.calls != 1 || authority.gotPath != want {
		t.Fatalf("resolved=%q authority=%+v", got, authority)
	}
	authority.err = errors.New("broker cannot verify ownership")
	if _, err := resolver.ResolveBootstrapCgroupPath(context.Background(), validTestStartRequest()); !errors.Is(err, ErrCgroupBindingNotAuthorized) {
		t.Fatalf("unverified desktop authority error=%v", err)
	}
}

func TestResolverRejectsMissingRevokedAndWrongDeploymentBindings(t *testing.T) {
	store := newTestBindingStore(t)
	reader := &bindingTestSystemdReader{snapshot: SystemdUnitSnapshot{
		Name: "pride-host.service", ControlGroup: "/system.slice/pride-host.service", ActiveState: "active", Delegate: true, DelegateControllers: []string{"cpu", "memory", "pids", "io"},
	}}
	resolver, err := NewSQLiteBootstrapCgroupPathResolver(store, DeploymentSystemdService, "/sys/fs/cgroup", "host-session-01", reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.ResolveBootstrapCgroupPath(context.Background(), validTestStartRequest()); !errors.Is(err, ErrCgroupBindingNotAuthorized) {
		t.Fatalf("missing binding error=%v", err)
	}
	b := validTestBinding(DeploymentDesktop)
	if err := store.Create(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.ResolveBootstrapCgroupPath(context.Background(), validTestStartRequest()); !errors.Is(err, ErrCgroupBindingNotAuthorized) {
		t.Fatalf("wrong deployment binding error=%v", err)
	}
}

func TestResolverRejectsBindingFromPreviousHostSession(t *testing.T) {
	store := newTestBindingStore(t)
	binding := validTestBinding(DeploymentSystemdService)
	if err := store.Create(context.Background(), binding); err != nil {
		t.Fatal(err)
	}
	reader := &bindingTestSystemdReader{snapshot: SystemdUnitSnapshot{
		Name: binding.ManagerUnit, ControlGroup: "/system.slice/pride-host.service",
		ActiveState: "active", Delegate: true,
		DelegateControllers: []string{"cpu", "memory", "pids", "io"},
	}}
	resolver, err := NewSQLiteBootstrapCgroupPathResolver(
		store, DeploymentSystemdService, "/sys/fs/cgroup", "new-host-session", reader, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.ResolveBootstrapCgroupPath(context.Background(), validTestStartRequest()); !errors.Is(err, ErrCgroupBindingNotAuthorized) {
		t.Fatalf("previous Host session binding error = %v, want fail closed", err)
	}
}

func TestSQLiteCgroupBindingStoreMigratesVersionOneRemovalEvidence(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	statements := []string{
		`CREATE TABLE host_linux_cgroup_binding_schema (
			singleton INTEGER PRIMARY KEY CHECK(singleton=1), version INTEGER NOT NULL CHECK(version>0)
		)`,
		`INSERT INTO host_linux_cgroup_binding_schema(singleton,version) VALUES(1,1)`,
		`CREATE TABLE host_linux_cgroup_bindings (
			instance_id TEXT NOT NULL, generation INTEGER NOT NULL, plugin_id TEXT NOT NULL,
			plugin_version TEXT NOT NULL, artifact_sha256 TEXT NOT NULL, operation_id TEXT NOT NULL,
			host_session_id TEXT NOT NULL, deployment_mode TEXT NOT NULL, manager_unit TEXT NOT NULL,
			relative_path TEXT NOT NULL, state TEXT NOT NULL, revision INTEGER NOT NULL,
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL, PRIMARY KEY(instance_id,generation)
		)`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	store, err := NewSQLiteCgroupBindingStore(context.Background(), db)
	if err != nil {
		t.Fatalf("migrate v1 binding schema: %v", err)
	}
	binding := validTestBinding(DeploymentSystemdService)
	if err := store.Create(context.Background(), binding); err != nil {
		t.Fatalf("create binding after migration: %v", err)
	}
	got, err := store.GetLatest(context.Background(), binding.Identity.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Removed {
		t.Fatal("new binding unexpectedly marked removed")
	}
	if err := store.Revoke(context.Background(), binding.Identity.InstanceID, binding.Generation, binding.Revision); err != nil {
		t.Fatal(err)
	}
	revoked, err := store.GetLatest(context.Background(), binding.Identity.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkRemoved(context.Background(), binding.Identity.InstanceID, binding.Generation, revoked.Revision); err != nil {
		t.Fatal(err)
	}
}
