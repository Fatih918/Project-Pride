//go:build linux

package linux

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"pride-plugin-module/lifecycle"
)

const (
	cgroupBindingSchemaVersion = 2
	CgroupBindingReady         = "READY"
	CgroupBindingRevoked       = "REVOKED"
)

var (
	ErrCgroupBindingInvalid       = errors.New("invalid Host-owned cgroup binding")
	ErrCgroupBindingMissing       = errors.New("Host-owned cgroup binding not found")
	ErrCgroupBindingConflict      = errors.New("Host-owned cgroup binding conflict")
	ErrCgroupBindingSchemaVersion = errors.New("unsupported Host cgroup binding schema version")
)

// CgroupBinding is durable Host-owned authority metadata. RelativePath is
// relative to a Host-configured cgroup2 mount root; it is never accepted from
// Plugin metadata or a RuntimeStartRequest.
type CgroupBinding struct {
	Identity       lifecycle.RuntimeIdentity
	OperationID    string
	HostSessionID  string
	Generation     int64
	Revision       int64
	DeploymentMode DeploymentMode
	ManagerUnit    string
	RelativePath   string
	State          string
	Removed        bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (b CgroupBinding) Validate() error {
	if b.Identity.Validate() != nil ||
		strings.TrimSpace(b.OperationID) == "" || len(b.OperationID) > 128 ||
		strings.TrimSpace(b.HostSessionID) == "" || len(b.HostSessionID) > 128 ||
		b.Generation < 1 || b.Revision < 1 ||
		(b.DeploymentMode != DeploymentSystemdService && b.DeploymentMode != DeploymentDesktop) ||
		!validCgroupRelativePath(b.RelativePath) ||
		(b.State != CgroupBindingReady && b.State != CgroupBindingRevoked) ||
		(b.Removed && b.State != CgroupBindingRevoked) ||
		b.CreatedAt.IsZero() || b.UpdatedAt.IsZero() || b.UpdatedAt.Before(b.CreatedAt) {
		return ErrCgroupBindingInvalid
	}
	if b.DeploymentMode == DeploymentSystemdService {
		if !validSystemdServiceName(b.ManagerUnit) {
			return ErrCgroupBindingInvalid
		}
	} else if b.ManagerUnit != "" {
		return ErrCgroupBindingInvalid
	}
	return nil
}

func validCgroupRelativePath(value string) bool {
	if value == "" || strings.ContainsRune(value, 0) || strings.Contains(value, "\\") ||
		path.IsAbs(value) || path.Clean(value) != value {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// CgroupBindingStore persists the trusted mapping from an immutable runtime
// identity and launch operation to a cgroup path and deployment authority.
type CgroupBindingReader interface {
	GetLatest(context.Context, string) (CgroupBinding, error)
}

type CgroupBindingStore interface {
	CgroupBindingReader
	Create(context.Context, CgroupBinding) error
	Revoke(context.Context, string, int64, int64) error
	MarkRemoved(context.Context, string, int64, int64) error
}

type SQLiteCgroupBindingReader struct{ db *sql.DB }

func NewSQLiteCgroupBindingReader(db *sql.DB) (*SQLiteCgroupBindingReader, error) {
	if db == nil {
		return nil, ErrCgroupBindingInvalid
	}
	return &SQLiteCgroupBindingReader{db: db}, nil
}

func (s *SQLiteCgroupBindingReader) GetLatest(ctx context.Context, instanceID string) (CgroupBinding, error) {
	return getLatestCgroupBinding(ctx, s.db, instanceID)
}

type SQLiteCgroupBindingStore struct{ db *sql.DB }

func NewSQLiteCgroupBindingStore(ctx context.Context, db *sql.DB) (*SQLiteCgroupBindingStore, error) {
	if ctx == nil || db == nil {
		return nil, ErrCgroupBindingInvalid
	}
	store := &SQLiteCgroupBindingStore{db: db}
	if err := store.migrate(ctx); err != nil {
		return nil, err
	}
	return store, nil
}

func (s *SQLiteCgroupBindingStore) migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin cgroup binding migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS host_linux_cgroup_binding_schema (
		singleton INTEGER PRIMARY KEY CHECK(singleton=1), version INTEGER NOT NULL CHECK(version>0)
	)`); err != nil {
		return fmt.Errorf("create cgroup binding schema metadata: %w", err)
	}
	var version int
	err = tx.QueryRowContext(ctx, "SELECT version FROM host_linux_cgroup_binding_schema WHERE singleton=1").Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		version = 0
	} else if err != nil {
		return fmt.Errorf("read cgroup binding schema version: %w", err)
	}
	if version > cgroupBindingSchemaVersion {
		return fmt.Errorf("%w: found %d, supported %d", ErrCgroupBindingSchemaVersion, version, cgroupBindingSchemaVersion)
	}
	if version == 1 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE host_linux_cgroup_bindings ADD COLUMN removed INTEGER NOT NULL DEFAULT 0 CHECK(removed IN (0,1))`); err != nil {
			return fmt.Errorf("add cgroup binding removal evidence: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE host_linux_cgroup_binding_schema SET version=? WHERE singleton=1", cgroupBindingSchemaVersion); err != nil {
			return fmt.Errorf("record cgroup binding schema version: %w", err)
		}
		version = cgroupBindingSchemaVersion
	}
	if version == 0 {
		statements := []string{
			`CREATE TABLE host_linux_cgroup_bindings (
				instance_id TEXT NOT NULL, generation INTEGER NOT NULL CHECK(generation>0),
				plugin_id TEXT NOT NULL, plugin_version TEXT NOT NULL, artifact_sha256 TEXT NOT NULL,
				operation_id TEXT NOT NULL, host_session_id TEXT NOT NULL,
				deployment_mode TEXT NOT NULL CHECK(deployment_mode IN ('systemd-service','desktop')),
				manager_unit TEXT NOT NULL, relative_path TEXT NOT NULL,
				state TEXT NOT NULL CHECK(state IN ('READY','REVOKED')),
				removed INTEGER NOT NULL DEFAULT 0 CHECK(removed IN (0,1)),
				revision INTEGER NOT NULL CHECK(revision>0), created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
				PRIMARY KEY(instance_id,generation)
			)`,
			`CREATE UNIQUE INDEX host_linux_cgroup_bindings_one_ready
				ON host_linux_cgroup_bindings(instance_id) WHERE state='READY'`,
			`CREATE INDEX host_linux_cgroup_bindings_identity
				ON host_linux_cgroup_bindings(instance_id,artifact_sha256,operation_id)`,
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("create cgroup binding schema: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO host_linux_cgroup_binding_schema(singleton,version) VALUES(1,?)", cgroupBindingSchemaVersion); err != nil {
			return fmt.Errorf("record cgroup binding schema version: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit cgroup binding migration: %w", err)
	}
	return nil
}

func (s *SQLiteCgroupBindingStore) Create(ctx context.Context, binding CgroupBinding) error {
	if ctx == nil || binding.State != CgroupBindingReady || binding.Revision != 1 || binding.Validate() != nil {
		return ErrCgroupBindingInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin cgroup binding creation: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var previous int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(generation),0) FROM host_linux_cgroup_bindings WHERE instance_id=?", binding.Identity.InstanceID).Scan(&previous); err != nil {
		return fmt.Errorf("read previous cgroup binding generation: %w", err)
	}
	if binding.Generation != previous+1 {
		return ErrCgroupBindingConflict
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO host_linux_cgroup_bindings (
		instance_id,generation,plugin_id,plugin_version,artifact_sha256,operation_id,host_session_id,
		deployment_mode,manager_unit,relative_path,state,removed,revision,created_at,updated_at
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		binding.Identity.InstanceID, binding.Generation, binding.Identity.Artifact.PluginID,
		binding.Identity.Artifact.PluginVersion, binding.Identity.Artifact.SHA256, binding.OperationID,
		binding.HostSessionID, binding.DeploymentMode, binding.ManagerUnit, binding.RelativePath,
		binding.State, 0, binding.Revision, formatBindingTime(binding.CreatedAt), formatBindingTime(binding.UpdatedAt))
	if err != nil {
		return fmt.Errorf("insert Host cgroup binding: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit Host cgroup binding: %w", err)
	}
	return nil
}

func (s *SQLiteCgroupBindingStore) GetLatest(ctx context.Context, instanceID string) (CgroupBinding, error) {
	return getLatestCgroupBinding(ctx, s.db, instanceID)
}

func getLatestCgroupBinding(ctx context.Context, db *sql.DB, instanceID string) (CgroupBinding, error) {
	if ctx == nil || db == nil || strings.TrimSpace(instanceID) == "" || len(instanceID) > 128 {
		return CgroupBinding{}, ErrCgroupBindingInvalid
	}
	var b CgroupBinding
	var created, updated string
	err := db.QueryRowContext(ctx, `SELECT instance_id,generation,plugin_id,plugin_version,artifact_sha256,
		operation_id,host_session_id,deployment_mode,manager_unit,relative_path,state,removed,revision,created_at,updated_at
		FROM host_linux_cgroup_bindings WHERE instance_id=? ORDER BY generation DESC LIMIT 1`, instanceID).Scan(
		&b.Identity.InstanceID, &b.Generation, &b.Identity.Artifact.PluginID, &b.Identity.Artifact.PluginVersion,
		&b.Identity.Artifact.SHA256, &b.OperationID, &b.HostSessionID, &b.DeploymentMode, &b.ManagerUnit,
		&b.RelativePath, &b.State, &b.Removed, &b.Revision, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return CgroupBinding{}, ErrCgroupBindingMissing
	}
	if err != nil {
		return CgroupBinding{}, fmt.Errorf("read Host cgroup binding: %w", err)
	}
	b.Identity.Artifact.Validate()
	b.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return CgroupBinding{}, ErrCgroupBindingInvalid
	}
	b.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
	if err != nil || b.Validate() != nil {
		return CgroupBinding{}, ErrCgroupBindingInvalid
	}
	return b, nil
}

func (s *SQLiteCgroupBindingStore) Revoke(ctx context.Context, instanceID string, generation, expectedRevision int64) error {
	if ctx == nil || strings.TrimSpace(instanceID) == "" || generation < 1 || expectedRevision < 1 {
		return ErrCgroupBindingInvalid
	}
	result, err := s.db.ExecContext(ctx, `UPDATE host_linux_cgroup_bindings SET state='REVOKED',revision=revision+1
		WHERE instance_id=? AND generation=? AND revision=? AND state='READY'`, instanceID, generation, expectedRevision)
	if err != nil {
		return fmt.Errorf("revoke Host cgroup binding: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect cgroup binding revocation: %w", err)
	}
	if changed != 1 {
		return ErrCgroupBindingConflict
	}
	return nil
}

func (s *SQLiteCgroupBindingStore) MarkRemoved(ctx context.Context, instanceID string, generation, expectedRevision int64) error {
	if ctx == nil || strings.TrimSpace(instanceID) == "" || generation < 1 || expectedRevision < 1 {
		return ErrCgroupBindingInvalid
	}
	result, err := s.db.ExecContext(ctx, `UPDATE host_linux_cgroup_bindings SET removed=1,revision=revision+1
		WHERE instance_id=? AND generation=? AND revision=? AND state='REVOKED' AND removed=0`,
		instanceID, generation, expectedRevision)
	if err != nil {
		return fmt.Errorf("record Host cgroup removal: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect cgroup removal record: %w", err)
	}
	if changed == 1 {
		return nil
	}
	current, readErr := s.GetLatest(ctx, instanceID)
	if readErr == nil && current.Generation == generation && current.State == CgroupBindingRevoked && current.Removed {
		return nil
	}
	return ErrCgroupBindingConflict
}

func formatBindingTime(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) }
