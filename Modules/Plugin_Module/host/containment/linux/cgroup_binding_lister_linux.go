//go:build linux

package linux

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// CgroupBindingLister returns one latest durable generation per runtime
// instance. It is intentionally separate from CgroupBindingReader so existing
// request-time resolvers do not need a collection capability.
type CgroupBindingLister interface {
	ListLatest(context.Context) ([]CgroupBinding, error)
}

func (s *SQLiteCgroupBindingReader) ListLatest(ctx context.Context) ([]CgroupBinding, error) {
	if s == nil || s.db == nil || ctx == nil {
		return nil, ErrCgroupBindingInvalid
	}
	return listLatestCgroupBindings(ctx, s.db)
}

func (s *SQLiteCgroupBindingStore) ListLatest(ctx context.Context) ([]CgroupBinding, error) {
	if s == nil || s.db == nil || ctx == nil {
		return nil, ErrCgroupBindingInvalid
	}
	return listLatestCgroupBindings(ctx, s.db)
}

func listLatestCgroupBindings(ctx context.Context, db *sql.DB) ([]CgroupBinding, error) {
	rows, err := db.QueryContext(ctx, `SELECT instance_id FROM host_linux_cgroup_bindings b
		WHERE generation=(SELECT MAX(latest.generation) FROM host_linux_cgroup_bindings latest
			WHERE latest.instance_id=b.instance_id)
		ORDER BY instance_id`)
	if err != nil {
		return nil, fmt.Errorf("list latest Host cgroup bindings: %w", err)
	}
	defer rows.Close()
	var instanceIDs []string
	for rows.Next() {
		var instanceID string
		if err := rows.Scan(&instanceID); err != nil {
			return nil, fmt.Errorf("scan latest Host cgroup binding identity: %w", err)
		}
		if strings.TrimSpace(instanceID) == "" {
			return nil, ErrCgroupBindingInvalid
		}
		instanceIDs = append(instanceIDs, instanceID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate latest Host cgroup bindings: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close latest Host cgroup binding rows: %w", err)
	}
	bindings := make([]CgroupBinding, 0, len(instanceIDs))
	for _, instanceID := range instanceIDs {
		binding, err := getLatestCgroupBinding(ctx, db, instanceID)
		if err != nil {
			if errors.Is(err, ErrCgroupBindingMissing) {
				return nil, ErrCgroupBindingConflict
			}
			return nil, err
		}
		if err := binding.Validate(); err != nil {
			return nil, err
		}
		bindings = append(bindings, binding)
	}
	return bindings, nil
}

var _ CgroupBindingLister = (*SQLiteCgroupBindingReader)(nil)
var _ CgroupBindingLister = (*SQLiteCgroupBindingStore)(nil)
