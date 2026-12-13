package credentialledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type SQLiteStore struct {
	db *sql.DB
}

// OpenSQLite opens a Host-owned ledger database. The parent directory must
// already exist and be private to the Host account (no group/other access).
// Existing database files must be regular files with no group/other access.
// The Host deployment provisioner remains responsible for validating OS
// ownership of the directory and file.
func OpenSQLite(path string) (*SQLiteStore, error) {
	if !filepath.IsAbs(path) || strings.TrimSpace(path) != path {
		return nil, errors.New("credential ledger path must be absolute")
	}
	parent := filepath.Dir(path)
	dirInfo, err := os.Lstat(parent)
	if err != nil {
		return nil, fmt.Errorf("stat credential ledger directory: %w", err)
	}
	if !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 || dirInfo.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("credential ledger directory ownership boundary is unsafe")
	}

	info, err := os.Lstat(path)
	switch {
	case err == nil:
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 {
			return nil, errors.New("credential ledger file type or permissions are unsafe")
		}
	case errors.Is(err, os.ErrNotExist):
		file, createErr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if createErr != nil {
			return nil, fmt.Errorf("create credential ledger: %w", createErr)
		}
		if closeErr := file.Close(); closeErr != nil {
			return nil, fmt.Errorf("close new credential ledger: %w", closeErr)
		}
	default:
		return nil, fmt.Errorf("inspect credential ledger: %w", err)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open credential ledger database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	fail := func(err error) (*SQLiteStore, error) {
		_ = db.Close()
		return nil, err
	}
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=FULL",
		"PRAGMA busy_timeout=5000",
		"PRAGMA foreign_keys=ON",
	} {
		if _, err := db.Exec(pragma); err != nil {
			return fail(fmt.Errorf("configure credential ledger: %w", err))
		}
	}
	if err := migrate(db); err != nil {
		return fail(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fail(fmt.Errorf("restrict credential ledger permissions: %w", err))
	}
	return &SQLiteStore{db: db}, nil
}

func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read credential ledger schema version: %w", err)
	}
	if version > 1 {
		return fmt.Errorf("unsupported credential ledger schema version %d", version)
	}
	if version == 1 {
		return nil
	}
	const schema = `
CREATE TABLE credential_ownership (
    installation_id TEXT NOT NULL,
    workload_id TEXT NOT NULL,
    purpose INTEGER NOT NULL,
    credential_ref TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('pending', 'active', 'revoking', 'revoked')),
    revision INTEGER NOT NULL CHECK (revision >= 1),
    created_at_ns INTEGER NOT NULL,
    updated_at_ns INTEGER NOT NULL,
    PRIMARY KEY (installation_id, workload_id, purpose, credential_ref)
);
CREATE INDEX credential_ownership_state_idx
    ON credential_ownership(state, updated_at_ns);
PRAGMA user_version = 1;
`
	if _, err := db.Exec(schema); err != nil {
		return fmt.Errorf("migrate credential ownership ledger: %w", err)
	}
	return nil
}

func (s *SQLiteStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *SQLiteStore) CreatePending(ctx context.Context, key Key) (Record, error) {
	if s == nil || s.db == nil || !validKey(key) {
		return Record{}, ErrInvalidRecord
	}
	now := time.Now().UTC()
	result, err := s.db.ExecContext(ctx, `
INSERT INTO credential_ownership
(installation_id, workload_id, purpose, credential_ref, state, revision, created_at_ns, updated_at_ns)
VALUES (?, ?, ?, ?, ?, 1, ?, ?)
ON CONFLICT (installation_id, workload_id, purpose, credential_ref) DO NOTHING`,
		key.InstallationID, key.WorkloadID, key.Purpose, key.CredentialRef,
		string(StatePending), now.UnixNano(), now.UnixNano())
	if err != nil {
		return Record{}, fmt.Errorf("create pending credential ownership: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return Record{}, fmt.Errorf("read credential ownership insert result: %w", err)
	}
	if affected != 1 {
		return Record{}, ErrConflict
	}
	return Record{Key: key, State: StatePending, Revision: 1, CreatedAt: now, UpdatedAt: now}, nil
}

func (s *SQLiteStore) Get(ctx context.Context, key Key) (Record, error) {
	if s == nil || s.db == nil || !validKey(key) {
		return Record{}, ErrInvalidRecord
	}
	return scanRecord(s.db.QueryRowContext(ctx, selectRecord+`
WHERE installation_id=? AND workload_id=? AND purpose=? AND credential_ref=?`,
		key.InstallationID, key.WorkloadID, key.Purpose, key.CredentialRef))
}

func (s *SQLiteStore) List(ctx context.Context) ([]Record, error) {
	if s == nil || s.db == nil {
		return nil, ErrInvalidRecord
	}
	rows, err := s.db.QueryContext(ctx, selectRecord+" ORDER BY installation_id, workload_id, purpose, credential_ref")
	if err != nil {
		return nil, fmt.Errorf("list credential ownership records: %w", err)
	}
	defer rows.Close()
	var records []Record
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate credential ownership records: %w", err)
	}
	return records, nil
}

func (s *SQLiteStore) Transition(ctx context.Context, key Key, expected State, expectedRevision int64, next State) (Record, error) {
	if s == nil || s.db == nil || !validKey(key) || !validState(expected) || !validState(next) || expectedRevision < 1 {
		return Record{}, ErrInvalidRecord
	}
	if !validTransition(expected, next) {
		return Record{}, ErrInvalidTransition
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Record{}, fmt.Errorf("begin credential ownership transition: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC()
	result, err := tx.ExecContext(ctx, `
UPDATE credential_ownership
SET state=?, revision=revision+1, updated_at_ns=?
WHERE installation_id=? AND workload_id=? AND purpose=? AND credential_ref=?
  AND state=? AND revision=?`,
		string(next), now.UnixNano(), key.InstallationID, key.WorkloadID,
		key.Purpose, key.CredentialRef, string(expected), expectedRevision)
	if err != nil {
		return Record{}, fmt.Errorf("transition credential ownership: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return Record{}, fmt.Errorf("read credential ownership transition result: %w", err)
	}
	if affected != 1 {
		_, getErr := scanRecord(tx.QueryRowContext(ctx, selectRecord+`
WHERE installation_id=? AND workload_id=? AND purpose=? AND credential_ref=?`,
			key.InstallationID, key.WorkloadID, key.Purpose, key.CredentialRef))
		if errors.Is(getErr, ErrNotFound) {
			return Record{}, ErrNotFound
		}
		return Record{}, ErrConflict
	}
	record, err := scanRecord(tx.QueryRowContext(ctx, selectRecord+`
WHERE installation_id=? AND workload_id=? AND purpose=? AND credential_ref=?`,
		key.InstallationID, key.WorkloadID, key.Purpose, key.CredentialRef))
	if err != nil {
		return Record{}, err
	}
	if err := tx.Commit(); err != nil {
		return Record{}, fmt.Errorf("commit credential ownership transition: %w", err)
	}
	return record, nil
}

const selectRecord = `SELECT installation_id, workload_id, purpose, credential_ref, state, revision, created_at_ns, updated_at_ns
FROM credential_ownership`

type rowScanner interface {
	Scan(...any) error
}

func scanRecord(row rowScanner) (Record, error) {
	var record Record
	var state string
	var created, updated int64
	if err := row.Scan(&record.InstallationID, &record.WorkloadID, &record.Purpose,
		&record.CredentialRef, &state, &record.Revision, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Record{}, ErrNotFound
		}
		return Record{}, fmt.Errorf("scan credential ownership record: %w", err)
	}
	record.State = State(state)
	record.CreatedAt = time.Unix(0, created).UTC()
	record.UpdatedAt = time.Unix(0, updated).UTC()
	if !validKey(record.Key) || !validState(record.State) || record.Revision < 1 {
		return Record{}, ErrInvalidRecord
	}
	return record, nil
}
