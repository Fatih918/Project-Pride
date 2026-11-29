package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"pride-plugin-module/domain"
	"pride-plugin-module/installation"
)

func validOperation(id, pluginID, version string, now time.Time) installation.InstallationOperation {
	return installation.InstallationOperation{
		OperationID: installation.OperationID(id), PluginID: domain.PluginID(pluginID),
		TargetVersion: version, Kind: installation.KindInstall, Phase: installation.PhasePreparing,
		SourceReference: "registry://release/" + pluginID + "/" + version,
		CreatedAt:       now, UpdatedAt: now,
	}
}

func completeInstallation(t *testing.T, repository *Repository, operation installation.InstallationOperation, plugin domain.Plugin, digest string) {
	t.Helper()
	ctx := context.Background()
	if err := repository.BeginOperation(ctx, operation); err != nil {
		t.Fatal(err)
	}
	staging := "temporary/" + string(operation.OperationID)
	finalPath := "installed/" + string(plugin.ID) + "/" + plugin.Manifest.Version
	if err := repository.RecordStaged(ctx, operation.OperationID, installation.StagedArtifact{StagingPath: staging, DescriptorJSON: []byte(`{"schema_version":"1.0.0"}`)}); err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(plugin.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	verified := installation.VerifiedArtifact{FinalArtifactPath: finalPath, DigestAlgorithm: "sha256", DigestValue: digest, VerificationPolicy: "marketplace-policy-v1", ManifestJSON: string(manifest)}
	if err := repository.RecordVerified(ctx, operation.OperationID, verified); err != nil {
		t.Fatal(err)
	}
	if err := repository.RecordPromoted(ctx, operation.OperationID, finalPath); err != nil {
		t.Fatal(err)
	}
	version := installation.InstalledVersion{PluginID: plugin.ID, Version: plugin.Manifest.Version, ArtifactPath: finalPath,
		SourceReference: operation.SourceReference, DigestAlgorithm: verified.DigestAlgorithm, DigestValue: digest,
		VerificationPolicy: verified.VerificationPolicy, ManifestJSON: string(manifest), InstalledAt: time.Now().UTC(), Selected: true}
	if err := repository.CommitInstallation(ctx, operation.OperationID, plugin, version); err != nil {
		t.Fatal(err)
	}
}

func TestInstallationCommitAndReopen(t *testing.T) {
	repository, path := openTestRepository(t)
	plugin := testPlugin("plugin.install")
	op := validOperation("op-install-1", string(plugin.ID), plugin.Manifest.Version, time.Now().UTC())
	completeInstallation(t, repository, op, plugin, "digest-one")
	selected, err := repository.GetSelectedVersion(context.Background(), plugin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !selected.Selected || selected.Version != plugin.Manifest.Version {
		t.Fatalf("unexpected selected version: %#v", selected)
	}
	persistedPlugin, err := repository.Get(context.Background(), plugin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persistedPlugin.Manifest.Version != plugin.Manifest.Version {
		t.Fatal("discovery Plugin row was not committed")
	}
	persistedOperation, err := repository.GetOperation(context.Background(), op.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if persistedOperation.Phase != installation.PhaseCommitted {
		t.Fatalf("phase = %s", persistedOperation.Phase)
	}
	if persistedOperation.DescriptorJSON != `{"schema_version":"1.0.0"}` {
		t.Fatalf("descriptor evidence was not persisted: %q", persistedOperation.DescriptorJSON)
	}
	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	versions, err := reopened.ListInstalledVersions(context.Background(), plugin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 1 || versions[0].DigestValue != "digest-one" {
		t.Fatalf("unexpected versions after reopen: %#v", versions)
	}
}

func TestInstallationUpdateSwitchesSelectionOnlyAtCommit(t *testing.T) {
	repository, _ := openTestRepository(t)
	ctx := context.Background()
	first := testPlugin("plugin.update")
	op1 := validOperation("op-update-1", string(first.ID), first.Manifest.Version, time.Now().UTC())
	completeInstallation(t, repository, op1, first, "digest-v1")
	second := first.Clone()
	second.Manifest.Version = "2.0.0"
	op2 := validOperation("op-update-2", string(second.ID), second.Manifest.Version, time.Now().UTC())
	op2.Kind = installation.KindUpdate
	if err := repository.BeginOperation(ctx, op2); err != nil {
		t.Fatal(err)
	}
	if err := repository.RecordStaged(ctx, op2.OperationID, installation.StagedArtifact{StagingPath: "temporary/op-update-2", DescriptorJSON: []byte(`{"schema_version":"1.0.0"}`)}); err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(second.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	finalPath := "installed/" + string(second.ID) + "/2.0.0"
	verified := installation.VerifiedArtifact{FinalArtifactPath: finalPath, DigestAlgorithm: "sha256", DigestValue: "digest-v2", VerificationPolicy: "marketplace-policy-v1", ManifestJSON: string(manifest)}
	if err := repository.RecordVerified(ctx, op2.OperationID, verified); err != nil {
		t.Fatal(err)
	}
	if err := repository.RecordPromoted(ctx, op2.OperationID, finalPath); err != nil {
		t.Fatal(err)
	}
	selected, err := repository.GetSelectedVersion(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if selected.Version != "1.2.3" {
		t.Fatalf("selection changed before commit: %s", selected.Version)
	}
	version := installation.InstalledVersion{PluginID: second.ID, Version: second.Manifest.Version, ArtifactPath: finalPath,
		SourceReference: op2.SourceReference, DigestAlgorithm: verified.DigestAlgorithm, DigestValue: verified.DigestValue,
		VerificationPolicy: verified.VerificationPolicy, ManifestJSON: string(manifest), InstalledAt: time.Now().UTC(), Selected: true}
	if err := repository.CommitInstallation(ctx, op2.OperationID, second, version); err != nil {
		t.Fatal(err)
	}
	selected, err = repository.GetSelectedVersion(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if selected.Version != "2.0.0" {
		t.Fatalf("selected version = %s", selected.Version)
	}
	versions, err := repository.ListInstalledVersions(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 {
		t.Fatalf("installed version count = %d", len(versions))
	}
}

func TestInstallationCommitMismatchDoesNotChangeSelection(t *testing.T) {
	repository, _ := openTestRepository(t)
	first := testPlugin("plugin.atomic")
	op1 := validOperation("op-atomic-1", string(first.ID), first.Manifest.Version, time.Now().UTC())
	completeInstallation(t, repository, op1, first, "digest-v1")
	second := first.Clone()
	second.Manifest.Version = "2.0.0"
	op2 := validOperation("op-atomic-2", string(second.ID), second.Manifest.Version, time.Now().UTC())
	if err := repository.BeginOperation(context.Background(), op2); err != nil {
		t.Fatal(err)
	}
	if err := repository.RecordStaged(context.Background(), op2.OperationID, installation.StagedArtifact{StagingPath: "temporary/op-atomic-2", DescriptorJSON: []byte(`{"schema_version":"1.0.0"}`)}); err != nil {
		t.Fatal(err)
	}
	manifest, _ := json.Marshal(second.Manifest)
	finalPath := "installed/" + string(second.ID) + "/2.0.0"
	verified := installation.VerifiedArtifact{FinalArtifactPath: finalPath, DigestAlgorithm: "sha256", DigestValue: "digest-v2", VerificationPolicy: "policy-v1", ManifestJSON: string(manifest)}
	if err := repository.RecordVerified(context.Background(), op2.OperationID, verified); err != nil {
		t.Fatal(err)
	}
	if err := repository.RecordPromoted(context.Background(), op2.OperationID, finalPath); err != nil {
		t.Fatal(err)
	}
	version := installation.InstalledVersion{PluginID: second.ID, Version: second.Manifest.Version, ArtifactPath: finalPath,
		SourceReference: op2.SourceReference, DigestAlgorithm: "sha256", DigestValue: "wrong-digest",
		VerificationPolicy: "policy-v1", ManifestJSON: string(manifest), InstalledAt: time.Now().UTC(), Selected: true}
	if err := repository.CommitInstallation(context.Background(), op2.OperationID, second, version); !errors.Is(err, installation.ErrRecordMismatch) {
		t.Fatalf("commit mismatch error = %v", err)
	}
	selected, err := repository.GetSelectedVersion(context.Background(), first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if selected.Version != "1.2.3" {
		t.Fatalf("failed commit changed selected version to %s", selected.Version)
	}
	versions, err := repository.ListInstalledVersions(context.Background(), first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 1 {
		t.Fatalf("failed commit left partial version record: %d", len(versions))
	}
}

func TestInstallationRejectsInvalidTransitionsAndConcurrentOperation(t *testing.T) {
	repository, _ := openTestRepository(t)
	now := time.Now().UTC()
	op := validOperation("op-state-1", "plugin.state", "1.0.0", now)
	if err := repository.BeginOperation(context.Background(), op); err != nil {
		t.Fatal(err)
	}
	if err := repository.BeginOperation(context.Background(), validOperation("op-state-2", "plugin.state", "2.0.0", now)); !errors.Is(err, installation.ErrOperationConflict) {
		t.Fatalf("active operation conflict = %v", err)
	}
	if err := repository.RecordPromoted(context.Background(), op.OperationID, "installed/plugin.state/1.0.0"); !errors.Is(err, installation.ErrInvalidTransition) {
		t.Fatalf("invalid transition = %v", err)
	}
	if err := repository.RecordStaged(context.Background(), op.OperationID, installation.StagedArtifact{StagingPath: "../escape"}); !errors.Is(err, installation.ErrInvalidRecord) {
		t.Fatalf("path traversal error = %v", err)
	}
}

func TestInstallationIncompleteOperationsAreOrdered(t *testing.T) {
	repository, _ := openTestRepository(t)
	base := time.Date(2026, 11, 5, 1, 0, 0, 0, time.UTC)
	for _, id := range []string{"op-b", "op-a"} {
		op := validOperation(id, "plugin."+id, "1.0.0", base)
		if err := repository.BeginOperation(context.Background(), op); err != nil {
			t.Fatal(err)
		}
	}
	ops, err := repository.ListIncompleteOperations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 2 || ops[0].OperationID != "op-a" || ops[1].OperationID != "op-b" {
		t.Fatalf("unexpected incomplete operation order: %#v", ops)
	}
}

func TestInstallationSchemaMigrationPreservesExistingPlugins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE plugins (
		plugin_id TEXT PRIMARY KEY NOT NULL,
		manifest_json TEXT NOT NULL,
		plugin_type TEXT NOT NULL,
		plugin_state TEXT NOT NULL,
		protected_metadata_json TEXT NOT NULL,
		available INTEGER NOT NULL CHECK (available IN (0, 1)),
		status_message TEXT NOT NULL,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`)
	if err != nil {
		t.Fatal(err)
	}
	plugin := testPlugin("plugin.migration")
	manifestJSON, err := json.Marshal(plugin.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	protectedJSON, err := json.Marshal(plugin.Protected)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO plugins (
		plugin_id, manifest_json, plugin_type, plugin_state, protected_metadata_json,
		available, status_message, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(plugin.ID), string(manifestJSON), pluginTypeName(plugin.Type), pluginStateName(plugin.State),
		string(protectedJSON), boolToInt(plugin.Available), plugin.StatusMessage,
		formatTime(plugin.CreatedAt), formatTime(plugin.UpdatedAt))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	repository, err := New(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	got, err := repository.Get(context.Background(), plugin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Manifest.Name != plugin.Manifest.Name || got.Manifest.Version != plugin.Manifest.Version {
		t.Fatal("existing Plugin row was not preserved during v1 to v2 migration")
	}
	var version int
	if err := repository.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != schemaVersion {
		t.Fatalf("schema version = %d, want %d", version, schemaVersion)
	}
	var tableCount int
	if err := repository.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'table' AND name IN ('installed_plugin_versions', 'plugin_installation_operations')`).Scan(&tableCount); err != nil {
		t.Fatal(err)
	}
	if tableCount != 2 {
		t.Fatalf("installation table count = %d, want 2", tableCount)
	}
}

func TestInstallationContextCancellation(t *testing.T) {
	repository, _ := openTestRepository(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := repository.BeginOperation(ctx, validOperation("op-cancel", "plugin.cancel", "1.0.0", time.Now().UTC())); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled BeginOperation = %v", err)
	}
	if _, err := repository.ListIncompleteOperations(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ListIncompleteOperations = %v", err)
	}
	if _, err := repository.ListInstalledVersions(ctx, "plugin.cancel"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ListInstalledVersions = %v", err)
	}
	if _, err := repository.GetSelectedVersion(ctx, "plugin.cancel"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled GetSelectedVersion = %v", err)
	}
}

func TestSchemaV3MigrationAddsDescriptorWithoutDroppingOperationRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "schema-v3.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE plugins (plugin_id TEXT PRIMARY KEY NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE installed_plugin_versions (
		plugin_id TEXT NOT NULL,
		version TEXT NOT NULL,
		PRIMARY KEY (plugin_id, version)
	)`); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE plugin_installation_operations (
		operation_id TEXT PRIMARY KEY NOT NULL,
		plugin_id TEXT NOT NULL,
		target_version TEXT NOT NULL,
		operation_kind TEXT NOT NULL,
		phase TEXT NOT NULL,
		staging_path TEXT,
		final_artifact_path TEXT,
		source_reference TEXT NOT NULL,
		digest_algorithm TEXT,
		digest_value TEXT,
		verification_policy TEXT,
		manifest_json TEXT,
		failure_code TEXT,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO plugin_installation_operations
		(operation_id, plugin_id, target_version, operation_kind, phase, source_reference, created_at, updated_at)
		VALUES ('legacy-op', 'plugin.legacy', '1.0.0', 'INSTALL', 'PREPARING', 'release:legacy', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA user_version = 3"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	repository, err := New(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	var version int
	if err := repository.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != schemaVersion {
		t.Fatalf("schema version = %d, want %d", version, schemaVersion)
	}
	var descriptorColumn int
	if err := repository.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('plugin_installation_operations')
		WHERE name = 'descriptor_json'`).Scan(&descriptorColumn); err != nil {
		t.Fatal(err)
	}
	if descriptorColumn != 1 {
		t.Fatalf("descriptor_json column count = %d, want 1", descriptorColumn)
	}
	var operationID string
	var descriptor sql.NullString
	if err := repository.db.QueryRow("SELECT operation_id, descriptor_json FROM plugin_installation_operations WHERE operation_id = 'legacy-op'").Scan(&operationID, &descriptor); err != nil {
		t.Fatal(err)
	}
	if operationID != "legacy-op" || descriptor.Valid {
		t.Fatalf("legacy operation was not preserved as evidence-incomplete: id=%q descriptor=%#v", operationID, descriptor)
	}
}

func TestRecordStagedRequiresBoundedJSONDescriptor(t *testing.T) {
	repository, _ := openTestRepository(t)
	ctx := context.Background()
	op := validOperation("op-descriptor-validation", "plugin.descriptor", "1.0.0", time.Now().UTC())
	if err := repository.BeginOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	for _, descriptor := range [][]byte{
		nil,
		[]byte("{"),
		make([]byte, (1<<20)+1),
	} {
		err := repository.RecordStaged(ctx, op.OperationID, installation.StagedArtifact{
			StagingPath: "temporary/op-descriptor-validation", DescriptorJSON: descriptor,
		})
		if !errors.Is(err, installation.ErrInvalidRecord) {
			t.Fatalf("invalid descriptor error = %v, want ErrInvalidRecord", err)
		}
	}
	persisted, err := repository.GetOperation(ctx, op.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Phase != installation.PhasePreparing || persisted.DescriptorJSON != "" {
		t.Fatalf("invalid descriptor changed operation state: %#v", persisted)
	}
}
