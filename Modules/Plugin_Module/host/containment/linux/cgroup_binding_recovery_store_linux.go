//go:build linux

package linux

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// SQLiteCgroupBindingRecoveryStore can only revoke or mark a generation
// removed. Construction is read-only with respect to schema: it never creates,
// migrates, or repairs tables. The recovery service must not be able to alter
// the Host database schema while recovering an interrupted runtime.
type SQLiteCgroupBindingRecoveryStore struct {
	db *sql.DB
}

func NewSQLiteCgroupBindingRecoveryStore(ctx context.Context, db *sql.DB) (*SQLiteCgroupBindingRecoveryStore, error) {
	if ctx == nil || db == nil {
		return nil, ErrCgroupBindingInvalid
	}
	var version int
	if err := db.QueryRowContext(ctx,
		"SELECT version FROM host_linux_cgroup_binding_schema WHERE singleton=1",
	).Scan(&version); err != nil {
		return nil, fmt.Errorf("%w: read existing cgroup binding schema version: %v", ErrCgroupBindingSchemaVersion, err)
	}
	if version != cgroupBindingSchemaVersion {
		return nil, fmt.Errorf("%w: recovery requires schema %d, found %d",
			ErrCgroupBindingSchemaVersion, cgroupBindingSchemaVersion, version)
	}
	rows, err := db.QueryContext(ctx, `SELECT instance_id,generation,plugin_id,plugin_version,artifact_sha256,
		operation_id,host_session_id,deployment_mode,manager_unit,relative_path,state,removed,revision,created_at,updated_at
		FROM host_linux_cgroup_bindings LIMIT 0`)
	if err != nil {
		return nil, fmt.Errorf("%w: existing binding table is incomplete: %v", ErrCgroupBindingSchemaVersion, err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("%w: close schema validation query: %v", ErrCgroupBindingSchemaVersion, err)
	}
	return &SQLiteCgroupBindingRecoveryStore{db: db}, nil
}

func (s *SQLiteCgroupBindingRecoveryStore) Revoke(
	ctx context.Context, instanceID string, generation, expectedRevision int64,
) error {
	if s == nil || s.db == nil || ctx == nil || strings.TrimSpace(instanceID) == "" ||
		generation < 1 || expectedRevision < 1 {
		return ErrCgroupBindingInvalid
	}
	result, err := s.db.ExecContext(ctx, `UPDATE host_linux_cgroup_bindings
		SET state='REVOKED',revision=revision+1
		WHERE instance_id=? AND generation=? AND revision=? AND state='READY' AND removed=0`,
		instanceID, generation, expectedRevision)
	if err != nil {
		return fmt.Errorf("revoke Host cgroup binding for recovery: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect recovery revocation result: %w", err)
	}
	if changed != 1 {
		return ErrCgroupBindingConflict
	}
	return nil
}

func (s *SQLiteCgroupBindingRecoveryStore) MarkRemoved(
	ctx context.Context, instanceID string, generation, expectedRevision int64,
) error {
	if s == nil || s.db == nil || ctx == nil || strings.TrimSpace(instanceID) == "" ||
		generation < 1 || expectedRevision < 1 {
		return ErrCgroupBindingInvalid
	}
	result, err := s.db.ExecContext(ctx, `UPDATE host_linux_cgroup_bindings
		SET removed=1,revision=revision+1
		WHERE instance_id=? AND generation=? AND revision=? AND state='REVOKED' AND removed=0`,
		instanceID, generation, expectedRevision)
	if err != nil {
		return fmt.Errorf("record recovered Host cgroup removal: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect recovered cgroup removal result: %w", err)
	}
	if changed == 1 {
		return nil
	}
	current, readErr := getLatestCgroupBinding(ctx, s.db, instanceID)
	if readErr == nil && current.Generation == generation &&
		current.State == CgroupBindingRevoked && current.Removed {
		return nil
	}
	if errors.Is(readErr, ErrCgroupBindingMissing) {
		return ErrCgroupBindingConflict
	}
	return errors.Join(ErrCgroupBindingConflict, readErr)
}

var _ PayloadBrokerBindingRecoveryStore = (*SQLiteCgroupBindingRecoveryStore)(nil)
