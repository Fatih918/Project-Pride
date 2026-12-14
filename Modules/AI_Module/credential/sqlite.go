package credential

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	_ "modernc.org/sqlite"
)

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(
	ctx context.Context,
	dsn string,
) (*SQLiteStore, error) {
	dsn = withCredentialBusyTimeout(dsn, 5000)

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite database: %w", err)
	}

	store := &SQLiteStore{db: db}
	if err := store.initialize(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func (s *SQLiteStore) initialize(ctx context.Context) error {
	const query = `
		CREATE TABLE IF NOT EXISTS credentials (
			ref TEXT PRIMARY KEY,
			value BLOB NOT NULL
		);
	`
	if _, err := s.db.ExecContext(ctx, query); err != nil {
		return fmt.Errorf("initialize credentials table: %w", err)
	}
	return nil
}

func (s *SQLiteStore) Get(
	ctx context.Context,
	ref string,
) (Credential, error) {
	const query = `
		SELECT ref, value
		FROM credentials
		WHERE ref = ?;
	`
	var credential Credential
	err := s.db.QueryRowContext(ctx, query, ref).Scan(&credential.Ref, &credential.Value)
	if errors.Is(err, sql.ErrNoRows) {
		return Credential{}, ErrNotFound
	}
	if err != nil {
		return Credential{}, fmt.Errorf("get credential: %w", err)
	}
	return credential, nil
}

func (s *SQLiteStore) Set(
	ctx context.Context,
	credential Credential,
) error {
	const query = `
		INSERT INTO credentials (ref, value)
		VALUES (?, ?)
		ON CONFLICT(ref)
		DO UPDATE SET value = excluded.value;
	`
	if _, err := s.db.ExecContext(ctx, query, credential.Ref, credential.Value); err != nil {
		return fmt.Errorf("set credential: %w", err)
	}
	return nil
}

// SetIfAbsent performs an atomic insert and never overwrites an existing
// credential payload, including when another process races the same ref.
func (s *SQLiteStore) SetIfAbsent(
	ctx context.Context,
	credential Credential,
) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("credential sqlite store must not be nil")
	}
	result, err := s.db.ExecContext(ctx,
		"INSERT INTO credentials (ref, value) VALUES (?, ?) ON CONFLICT(ref) DO NOTHING",
		credential.Ref, credential.Value,
	)
	if err != nil {
		return fmt.Errorf("create credential if absent: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect credential create result: %w", err)
	}
	if rows == 0 {
		return ErrAlreadyExists
	}
	return nil
}

func (s *SQLiteStore) Delete(
	ctx context.Context,
	ref string,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.db == nil {
		return fmt.Errorf("credential sqlite store must not be nil")
	}

	configurationsExist, err := s.tableExists(ctx, "ai_configurations")
	if err != nil {
		return fmt.Errorf("inspect AI configuration references: %w", err)
	}

	query := `
		DELETE FROM credentials
		WHERE ref = ?;
	`
	args := []any{ref}
	if configurationsExist {
		query = `
			DELETE FROM credentials
			WHERE ref = ?
			AND NOT EXISTS (
				SELECT 1
				FROM ai_configurations
				WHERE credential_ref = ?
			);
		`
		args = append(args, ref)
	}

	result, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("delete credential: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check deleted credential: %w", err)
	}
	if rows == 0 {
		if _, err := s.Get(ctx, ref); err != nil {
			if errors.Is(err, ErrNotFound) {
				return ErrNotFound
			}
			return fmt.Errorf("check credential after rejected deletion: %w", err)
		}
		return ErrInUse
	}
	return nil
}

func (s *SQLiteStore) tableExists(ctx context.Context, tableName string) (bool, error) {
	const query = `
		SELECT EXISTS(
			SELECT 1
			FROM sqlite_master
			WHERE type = 'table'
			AND name = ?
		);
	`
	var exists bool
	if err := s.db.QueryRowContext(ctx, query, tableName).Scan(&exists); err != nil {
		return false, err
	}
	return exists, nil
}

func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

var _ Store = (*SQLiteStore)(nil)
var _ CreateOnlyStore = (*SQLiteStore)(nil)

func withCredentialBusyTimeout(dsn string, milliseconds int) string {
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	return dsn + separator + fmt.Sprintf("_pragma=busy_timeout(%d)", milliseconds)
}
