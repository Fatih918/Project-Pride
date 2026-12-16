package configuration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ListPage returns configurations in deterministic reference order using
// keyset pagination. limit must be bounded by the caller.
func (s *SQLiteStore) ListPage(
	ctx context.Context,
	afterRef string,
	limit int,
) ([]AIConfiguration, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil {
		return nil, errors.New("configuration sqlite store must not be nil")
	}
	if limit <= 0 {
		return nil, errors.New("configuration page limit must be positive")
	}

	const query = `
	SELECT
		ref,
		name,
		type,
		implementation_ref,
		credential_ref,
		enabled
	FROM ai_configurations
	WHERE ref > ?
	ORDER BY ref ASC
	LIMIT ?;
	`
	rows, err := s.db.QueryContext(ctx, query, afterRef, limit)
	if err != nil {
		return nil, fmt.Errorf("list AI configurations: %w", err)
	}
	defer rows.Close()

	configurations := make([]AIConfiguration, 0, limit)
	for rows.Next() {
		var (
			configuration AIConfiguration
			enabled int
		)
		if err := rows.Scan(
			&configuration.Ref,
			&configuration.Name,
			&configuration.Type,
			&configuration.ImplementationRef,
			&configuration.CredentialRef,
			&enabled,
		); err != nil {
			return nil, fmt.Errorf("scan AI configuration list row: %w", err)
		}
		configuration.Enabled = enabled != 0
		configurations = append(configurations, configuration)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate AI configuration list: %w", err)
	}
	return configurations, nil
}

var _ ConfigurationLister = (*SQLiteStore)(nil)

// Keep database/sql referenced here as a compile-time reminder that this
// implementation deliberately uses a bounded database query, not GetByRef
// loops that could materialize arbitrary connection parameter maps.
var _ = (*sql.DB)(nil)
