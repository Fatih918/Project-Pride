package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"pride-plugin-module/domain"

	_ "modernc.org/sqlite"
)

func TestLifecycleSchemaV7CreatesTablesAndConstraints(t *testing.T) {
	repository, _ := openTestRepository(t)

	var version int
	if err := repository.db.QueryRowContext(context.Background(), "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 7 {
		t.Fatalf("schema version = %d, want 7", version)
	}

	for _, table := range []string{
		"plugin_lifecycle_records",
		"plugin_lifecycle_operations",
		"plugin_lifecycle_leases",
		"plugin_lifecycle_fencing_tokens",
		"plugin_runtime_instances",
	} {
		var name string
		if err := repository.db.QueryRowContext(context.Background(),
			"SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&name); err != nil {
			t.Fatalf("table %q missing: %v", table, err)
		}
	}

	plugin := testPlugin("plugin.lifecycle.schema")
	if err := repository.Create(context.Background(), plugin); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.db.ExecContext(context.Background(), `INSERT INTO plugin_lifecycle_fencing_tokens (plugin_id, last_token) VALUES (?, 0)`, plugin.ID); err == nil {
		t.Fatal("fencing token constraint accepted zero")
	}
	if _, err := repository.db.ExecContext(context.Background(), `INSERT INTO plugin_lifecycle_records (
		plugin_id, selected_version, desired_state, runtime_observation, revision, created_at, updated_at
	) VALUES (?, ?, 'RUNNING', 'UNKNOWN', 1, '2026-11-26T00:00:00Z', '2026-11-26T00:00:00Z')`,
		plugin.ID, plugin.Manifest.Version); err == nil {
		t.Fatal("desired-state constraint accepted an invalid value")
	}
}

func TestLifecycleSchemaV4UpgradePreservesData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugin-registry.sqlite")
	repository, err := New(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	plugin := testPlugin("plugin.lifecycle.migration")
	if err := repository.Create(context.Background(), plugin); err != nil {
		t.Fatal(err)
	}

	// Revert only the newly introduced v5 objects to model an existing v4
	// database while preserving all registry, installation, and trust data.
	for _, table := range []string{
		"plugin_lifecycle_leases",
		"plugin_lifecycle_fencing_tokens",
		"plugin_lifecycle_operations",
		"plugin_lifecycle_records",
		"plugin_runtime_instances",
	} {
		if _, err := repository.db.ExecContext(context.Background(), "DROP TABLE "+table); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repository.db.ExecContext(context.Background(), "PRAGMA user_version = 4"); err != nil {
		t.Fatal(err)
	}
	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := New(context.Background(), path)
	if err != nil {
		t.Fatalf("upgrade v4 database: %v", err)
	}
	defer upgraded.Close()

	var version int
	if err := upgraded.db.QueryRowContext(context.Background(), "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 7 {
		t.Fatalf("schema version after upgrade = %d, want 7", version)
	}
	got, err := upgraded.Get(context.Background(), plugin.ID)
	if err != nil {
		t.Fatalf("read preserved Plugin after upgrade: %v", err)
	}
	if got.ID != plugin.ID || got.Manifest.Version != plugin.Manifest.Version {
		t.Fatalf("v4 Plugin data changed during migration: %#v", got)
	}
}

func TestLifecycleSchemaV7RequiresRuntimeIdentityForStart(t *testing.T) {
	repository, _ := openTestRepository(t)
	plugin := testPlugin("plugin.lifecycle.start.identity")
	if err := repository.Create(context.Background(), plugin); err != nil {
		t.Fatal(err)
	}
	_, err := repository.db.ExecContext(context.Background(), `INSERT INTO plugin_lifecycle_operations (
		operation_id, request_fingerprint, principal_id, plugin_id, plugin_version, action, phase,
		created_at, updated_at
	) VALUES ('start-without-identity', '0123456789012345678901234567890123456789012345678901234567890123',
		'principal-1', ?, '1.2.3', 'START', 'REQUESTED', '2026-11-29T00:00:00Z', '2026-11-29T00:00:00Z')`,
		plugin.ID)
	if err == nil {
		t.Fatal("Start operation accepted without a persisted runtime instance identity")
	}
}

func TestLifecycleSchemaV7RejectsInvalidAuthorizationEvidenceShape(t *testing.T) {
	repository, _ := openTestRepository(t)
	plugin := testPlugin("plugin.lifecycle.evidence")
	if err := repository.Create(context.Background(), plugin); err != nil {
		t.Fatal(err)
	}
	_, err := repository.db.ExecContext(context.Background(), `INSERT INTO plugin_lifecycle_operations (
		operation_id, request_fingerprint, principal_id, plugin_id, plugin_version, action, phase,
		decision_id, policy_revision, evaluated_at, reason_code, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, 'ENABLE', 'REQUESTED', ?, NULL, NULL, NULL, ?, ?)`,
		"operation-evidence", "0123456789012345678901234567890123456789012345678901234567890123",
		"principal-1", plugin.ID, plugin.Manifest.Version, "decision-1",
		"2026-11-26T00:00:00Z", "2026-11-26T00:00:00Z")
	if err == nil {
		t.Fatal("authorization evidence constraint accepted a partial decision")
	}
}

func TestLifecycleSchemaV7RejectsInvalidRuntimeIntent(t *testing.T) {
	repository, _ := openTestRepository(t)
	plugin := testPlugin("plugin.lifecycle.intent.constraint")
	if err := repository.Create(context.Background(), plugin); err != nil {
		t.Fatal(err)
	}
	_, err := repository.db.ExecContext(context.Background(), `INSERT INTO plugin_lifecycle_records (
		plugin_id, selected_version, desired_state, runtime_observation, runtime_intent, revision, created_at, updated_at
	) VALUES (?, ?, 'DISABLED', 'UNKNOWN', 'RUNNING', 1, '2026-11-26T00:00:00Z', '2026-11-26T00:00:00Z')`,
		plugin.ID, plugin.Manifest.Version)
	if err == nil {
		t.Fatal("runtime intent constraint accepted an invalid value")
	}
}

func TestLifecycleSchemaRejectsStartedIntentWhenDisabled(t *testing.T) {
	repository, _ := openTestRepository(t)
	plugin := testPlugin("plugin.lifecycle.intent.disabled")
	if err := repository.Create(context.Background(), plugin); err != nil {
		t.Fatal(err)
	}
	_, err := repository.db.ExecContext(context.Background(), `INSERT INTO plugin_lifecycle_records (
		plugin_id, selected_version, desired_state, runtime_observation, runtime_intent, revision, created_at, updated_at
	) VALUES (?, ?, 'DISABLED', 'UNKNOWN', 'STARTED', 1, '2026-11-26T00:00:00Z', '2026-11-26T00:00:00Z')`,
		plugin.ID, plugin.Manifest.Version)
	if err == nil {
		t.Fatal("schema accepted Started runtime intent for a Disabled Plugin")
	}
}

func TestLifecycleSchemaV5MigrationDefaultsRuntimeIntentAndPreservesJournal(t *testing.T) {
	ctx := context.Background()
	databasePath := filepath.Join(t.TempDir(), "plugin-registry.sqlite")
	repository, err := New(ctx, databasePath)
	if err != nil {
		t.Fatal(err)
	}
	plugin := testPlugin("plugin.lifecycle.intent.migration")
	if err := repository.Create(ctx, plugin); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	if _, err := repository.db.ExecContext(ctx, `INSERT INTO installed_plugin_versions (
		plugin_id, version, artifact_path, source_reference, digest_algorithm, digest_value,
		verification_policy, verification_evidence_ref, manifest_json, installed_at, selected
	) VALUES (?, ?, 'installed/plugin.lifecycle.intent.migration/1.2.3', 'test:source', 'SHA-256',
		'0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef', 'test-policy', NULL, '{}', ?, 1)`,
		string(plugin.ID), plugin.Manifest.Version, formatLifeTime(now)); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.db.ExecContext(ctx, `INSERT INTO plugin_lifecycle_records (
		plugin_id, selected_version, desired_state, runtime_observation, runtime_intent, revision, created_at, updated_at
	) VALUES (?, ?, 'ENABLED', 'UNKNOWN', 'STOPPED', 1, ?, ?)`,
		string(plugin.ID), plugin.Manifest.Version, formatLifeTime(now), formatLifeTime(now)); err != nil {
		t.Fatal(err)
	}
	adapter := newLifecycleRepository(repository.db, func() time.Time { return now })
	operation := lifecycleTestOperation(plugin.ID, "migration-operation", now)
	if _, err := adapter.ReserveOperation(ctx, operation, lifecycleFingerprint("migration-operation")); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.db.ExecContext(ctx, "DROP TABLE plugin_runtime_instances"); err != nil {
		t.Fatalf("model v5 schema: %v", err)
	}
	if _, err := repository.db.ExecContext(ctx, "ALTER TABLE plugin_lifecycle_records DROP COLUMN runtime_intent"); err != nil {
		t.Fatalf("model v5 schema: %v", err)
	}
	if _, err := repository.db.ExecContext(ctx, "PRAGMA user_version = 5"); err != nil {
		t.Fatal(err)
	}
	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := New(ctx, databasePath)
	if err != nil {
		t.Fatalf("upgrade v5 database: %v", err)
	}
	defer upgraded.Close()

	var intent string
	if err := upgraded.db.QueryRowContext(ctx,
		"SELECT runtime_intent FROM plugin_lifecycle_records WHERE plugin_id=?", string(plugin.ID)).Scan(&intent); err != nil {
		t.Fatal(err)
	}
	if intent != "STOPPED" {
		t.Fatalf("migrated runtime intent = %q, want STOPPED", intent)
	}
	upgradedLifecycle := upgraded.Lifecycle()
	operationAfterMigration, err := upgradedLifecycle.GetOperation(ctx, "migration-operation")
	if err != nil || operationAfterMigration.Phase != domain.LifecycleOperationPhaseRequested {
		t.Fatalf("lifecycle operation was not preserved: %#v err=%v", operationAfterMigration, err)
	}
	var leaseCount int
	if err := upgraded.db.QueryRowContext(ctx, "SELECT count(*) FROM plugin_lifecycle_leases WHERE operation_id='migration-operation'").Scan(&leaseCount); err != nil {
		t.Fatal(err)
	}
	if leaseCount != 1 {
		t.Fatalf("preserved lease count = %d, want 1", leaseCount)
	}
	var version int
	if err := upgraded.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 7 {
		t.Fatalf("schema version after v5 migration = %d, want 7", version)
	}
}

func TestRepositoryEnablesForeignKeyEnforcement(t *testing.T) {
	repository, _ := openTestRepository(t)
	var enabled int
	if err := repository.db.QueryRowContext(context.Background(), "PRAGMA foreign_keys").Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if enabled != 1 {
		t.Fatalf("SQLite foreign_keys = %d, want 1", enabled)
	}

	_, err := repository.db.ExecContext(context.Background(), `INSERT INTO plugin_lifecycle_records (
		plugin_id, selected_version, desired_state, runtime_observation, revision, created_at, updated_at
	) VALUES ('plugin.missing', '1.0.0', 'DISABLED', 'UNKNOWN', 1, '2026-11-26T00:00:00.000000000Z', '2026-11-26T00:00:00.000000000Z')`)
	if err == nil {
		t.Fatal("lifecycle record accepted a Plugin ID that does not exist")
	}
}
