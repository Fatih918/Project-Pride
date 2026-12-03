package runtimeattachment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const attachmentSchemaVersion = 2

type SQLiteRepository struct {
	db *sql.DB
}

func NewSQLiteRepository(ctx context.Context, db *sql.DB) (*SQLiteRepository, error) {
	if db == nil {
		return nil, ErrInvalidRecord
	}
	r := &SQLiteRepository{db: db}
	if err := r.migrate(ctx); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *SQLiteRepository) migrate(ctx context.Context) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin runtime attachment migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS host_runtime_attachment_schema (
		singleton INTEGER PRIMARY KEY CHECK(singleton = 1),
		version INTEGER NOT NULL CHECK(version > 0)
	)`); err != nil {
		return fmt.Errorf("create runtime attachment schema metadata: %w", err)
	}
	var version int
	err = tx.QueryRowContext(ctx, "SELECT version FROM host_runtime_attachment_schema WHERE singleton=1").Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		version = 0
	} else if err != nil {
		return fmt.Errorf("read runtime attachment schema version: %w", err)
	}
	if version > attachmentSchemaVersion {
		return fmt.Errorf("%w: found %d, supported %d", ErrSchemaVersion, version, attachmentSchemaVersion)
	}
	if version == 1 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE host_runtime_attachments ADD COLUMN attachment_generation INTEGER NOT NULL DEFAULT 1 CHECK(attachment_generation > 0)`); err != nil {
			return fmt.Errorf("add attachment generation: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `ALTER TABLE host_runtime_attachments ADD COLUMN revision INTEGER NOT NULL DEFAULT 1 CHECK(revision > 0)`); err != nil {
			return fmt.Errorf("add repository revision: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE host_runtime_attachments SET attachment_generation=generation, revision=1`); err != nil {
			return fmt.Errorf("initialize attachment generation and revision: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE host_runtime_attachment_schema SET version=? WHERE singleton=1", attachmentSchemaVersion); err != nil {
			return fmt.Errorf("record runtime attachment schema version: %w", err)
		}
		version = attachmentSchemaVersion
	}
	if version == 0 {
		statements := []string{
			`CREATE TABLE host_runtime_attachments (
				instance_id TEXT PRIMARY KEY NOT NULL,
				plugin_id TEXT NOT NULL,
				plugin_version TEXT NOT NULL,
				artifact_sha256 TEXT NOT NULL,
				state TEXT NOT NULL CHECK(state IN ('PREPARING','SPAWNED','AUTHENTICATED','RELEASING','RELEASED','UNKNOWN')),
				attachment_generation INTEGER NOT NULL CHECK(attachment_generation > 0),
				revision INTEGER NOT NULL CHECK(revision > 0),
				platform TEXT NOT NULL CHECK(platform IN ('linux','darwin','windows')),
				host_session_id TEXT NOT NULL,
				process_pid INTEGER,
				process_generation TEXT,
				os_identity TEXT,
				executable_identity TEXT,
				workspace_locator TEXT NOT NULL,
				endpoint_locator TEXT NOT NULL,
				launch_operation_id TEXT NOT NULL,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE UNIQUE INDEX host_runtime_attachments_one_active_plugin
				ON host_runtime_attachments(plugin_id) WHERE state <> 'RELEASED'`,
			`CREATE UNIQUE INDEX host_runtime_attachments_process_locator
				ON host_runtime_attachments(platform, process_pid, process_generation)
				WHERE process_pid IS NOT NULL AND state <> 'RELEASED'`,
			`CREATE INDEX host_runtime_attachments_active
				ON host_runtime_attachments(state, updated_at) WHERE state <> 'RELEASED'`,
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("create runtime attachment schema: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO host_runtime_attachment_schema(singleton, version) VALUES(1, ?)", attachmentSchemaVersion); err != nil {
			return fmt.Errorf("record runtime attachment schema version: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit runtime attachment migration: %w", err)
	}
	return nil
}

func (r *SQLiteRepository) Create(ctx context.Context, record Record) error {
	if record.State != StatePreparing || record.AttachmentGeneration < 1 || record.Revision != 1 || record.Validate() != nil {
		return ErrInvalidRecord
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin runtime attachment creation: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var previousGeneration int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(attachment_generation), 0) FROM host_runtime_attachments WHERE plugin_id=?", record.Identity.PluginID).Scan(&previousGeneration); err != nil {
		return fmt.Errorf("read previous attachment generation: %w", err)
	}
	if record.AttachmentGeneration != previousGeneration+1 {
		return ErrConflict
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO host_runtime_attachments (
		instance_id, plugin_id, plugin_version, artifact_sha256, state, attachment_generation, revision,
		platform, host_session_id, process_pid, process_generation, os_identity,
		executable_identity, workspace_locator, endpoint_locator, launch_operation_id,
		created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		record.Identity.InstanceID, record.Identity.PluginID, record.Identity.PluginVersion,
		record.Identity.ArtifactSHA256, record.State, record.AttachmentGeneration, record.Revision, record.Platform,
		record.HostSessionID, nullablePID(record.Process.PID), nullableString(record.Process.ProcessGeneration),
		nullableString(record.Process.OSIdentity), nullableString(record.Process.ExecutableIdentity),
		record.WorkspaceLocator, record.EndpointLocator, record.LaunchOperationID,
		formatTime(record.CreatedAt), formatTime(record.UpdatedAt))
	if err != nil {
		return fmt.Errorf("create runtime attachment: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit runtime attachment creation: %w", err)
	}
	return nil
}

func (r *SQLiteRepository) Get(ctx context.Context, instanceID string) (Record, error) {
	if instanceID == "" || len(instanceID) > 128 {
		return Record{}, ErrInvalidRecord
	}
	record, err := scanRecord(r.db.QueryRowContext(ctx, selectRecord+" WHERE instance_id=?", instanceID))
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, fmt.Errorf("get runtime attachment: %w", err)
	}
	return record, nil
}

func (r *SQLiteRepository) ListActive(ctx context.Context, limit int) ([]Record, error) {
	if validateListLimit(limit) != nil {
		return nil, ErrInvalidRecord
	}
	rows, err := r.db.QueryContext(ctx, selectRecord+" WHERE state <> 'RELEASED' ORDER BY created_at, instance_id LIMIT ?", limit+1)
	if err != nil {
		return nil, fmt.Errorf("list runtime attachments: %w", err)
	}
	defer rows.Close()
	records := make([]Record, 0)
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("scan runtime attachment: %w", err)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate runtime attachments: %w", err)
	}
	if len(records) > limit {
		return nil, fmt.Errorf("%w: active attachment limit exceeded", ErrInvalidRecord)
	}
	return records, nil
}

func (r *SQLiteRepository) CompareAndSwap(ctx context.Context, next Record, expectedRevision int64) error {
	if expectedRevision < 1 || next.Revision != expectedRevision+1 || next.Validate() != nil {
		return ErrInvalidRecord
	}
	current, err := r.Get(ctx, next.Identity.InstanceID)
	if err != nil {
		return err
	}
	if current.Revision != expectedRevision {
		return ErrConflict
	}
	if current.AttachmentGeneration != next.AttachmentGeneration || current.Identity != next.Identity || !current.CreatedAt.Equal(next.CreatedAt) ||
		current.Platform != next.Platform || current.HostSessionID != next.HostSessionID ||
		current.WorkspaceLocator != next.WorkspaceLocator || current.EndpointLocator != next.EndpointLocator ||
		current.LaunchOperationID != next.LaunchOperationID || !validTransition(current.State, next.State) ||
		next.UpdatedAt.Before(current.UpdatedAt) {
		return ErrInvalidTransition
	}
	result, err := r.db.ExecContext(ctx, `UPDATE host_runtime_attachments SET
		state=?, revision=?, process_pid=?, process_generation=?, os_identity=?,
		executable_identity=?, updated_at=?
		WHERE instance_id=? AND revision=? AND state=?`,
		next.State, next.Revision, nullablePID(next.Process.PID), nullableString(next.Process.ProcessGeneration),
		nullableString(next.Process.OSIdentity), nullableString(next.Process.ExecutableIdentity),
		formatTime(next.UpdatedAt), next.Identity.InstanceID, expectedRevision, current.State)
	if err != nil {
		return fmt.Errorf("update runtime attachment: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check runtime attachment update: %w", err)
	}
	if changed != 1 {
		return ErrConflict
	}
	return nil
}

const selectRecord = `SELECT instance_id, plugin_id, plugin_version, artifact_sha256,
	state, attachment_generation, revision, platform, host_session_id, process_pid, process_generation,
	os_identity, executable_identity, workspace_locator, endpoint_locator,
	launch_operation_id, created_at, updated_at FROM host_runtime_attachments`

type rowScanner interface {
	Scan(...any) error
}

func scanRecord(row rowScanner) (Record, error) {
	var record Record
	var pid sql.NullInt64
	var processGeneration, osIdentity, executableIdentity sql.NullString
	var createdAt, updatedAt string
	err := row.Scan(
		&record.Identity.InstanceID, &record.Identity.PluginID, &record.Identity.PluginVersion,
		&record.Identity.ArtifactSHA256, &record.State, &record.AttachmentGeneration, &record.Revision, &record.Platform,
		&record.HostSessionID, &pid, &processGeneration, &osIdentity, &executableIdentity,
		&record.WorkspaceLocator, &record.EndpointLocator, &record.LaunchOperationID,
		&createdAt, &updatedAt,
	)
	if err != nil {
		return Record{}, err
	}
	if pid.Valid {
		record.Process.PID = pid.Int64
	}
	if processGeneration.Valid {
		record.Process.ProcessGeneration = processGeneration.String
	}
	if osIdentity.Valid {
		record.Process.OSIdentity = osIdentity.String
	}
	if executableIdentity.Valid {
		record.Process.ExecutableIdentity = executableIdentity.String
	}
	record.CreatedAt, err = time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return Record{}, ErrInvalidRecord
	}
	record.UpdatedAt, err = time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil || record.Validate() != nil {
		return Record{}, ErrInvalidRecord
	}
	return record, nil
}

func nullablePID(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

func nullableString(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func formatTime(v time.Time) string { return v.UTC().Format(time.RFC3339Nano) }
