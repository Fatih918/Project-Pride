//go:build linux

package linux

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	_ "modernc.org/sqlite"
)

func TestSQLiteCgroupBindingRecoveryStoreUpdatesWithoutMigration(t *testing.T) {
	hostStore := newTestBindingStore(t)
	binding := validTestBinding(DeploymentSystemdService)
	if err := hostStore.Create(context.Background(), binding); err != nil {
		t.Fatal(err)
	}
	recoveryStore, err := NewSQLiteCgroupBindingRecoveryStore(context.Background(), hostStore.db)
	if err != nil {
		t.Fatal(err)
	}
	if err := recoveryStore.Revoke(context.Background(), binding.Identity.InstanceID, binding.Generation, binding.Revision); err != nil {
		t.Fatal(err)
	}
	revoked, err := hostStore.GetLatest(context.Background(), binding.Identity.InstanceID)
	if err != nil || revoked.State != CgroupBindingRevoked || revoked.Revision != 2 || revoked.Removed {
		t.Fatalf("revoked binding=%+v err=%v", revoked, err)
	}
	if err := recoveryStore.MarkRemoved(context.Background(), binding.Identity.InstanceID, binding.Generation, revoked.Revision); err != nil {
		t.Fatal(err)
	}
	removed, err := hostStore.GetLatest(context.Background(), binding.Identity.InstanceID)
	if err != nil || removed.State != CgroupBindingRevoked || !removed.Removed || removed.Revision != 3 {
		t.Fatalf("removed binding=%+v err=%v", removed, err)
	}
	if err := recoveryStore.MarkRemoved(context.Background(), binding.Identity.InstanceID, binding.Generation, revoked.Revision); err != nil {
		t.Fatalf("idempotent removal evidence retry: %v", err)
	}
}

func TestSQLiteCgroupBindingRecoveryStoreDoesNotCreateMissingSchema(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := NewSQLiteCgroupBindingRecoveryStore(context.Background(), db); !errors.Is(err, ErrCgroupBindingSchemaVersion) {
		t.Fatalf("expected missing schema rejection, got %v", err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("recovery constructor created %d tables", count)
	}
}

func TestSQLiteCgroupBindingRecoveryStoreRejectsUnsupportedSchemaWithoutMutation(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE host_linux_cgroup_binding_schema (
		singleton INTEGER PRIMARY KEY CHECK(singleton=1), version INTEGER NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO host_linux_cgroup_binding_schema(singleton,version) VALUES(1,1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSQLiteCgroupBindingRecoveryStore(context.Background(), db); !errors.Is(err, ErrCgroupBindingSchemaVersion) {
		t.Fatalf("expected unsupported schema rejection, got %v", err)
	}
	var version int
	if err := db.QueryRow("SELECT version FROM host_linux_cgroup_binding_schema WHERE singleton=1").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 1 {
		t.Fatalf("recovery constructor mutated schema version to %d", version)
	}
}
