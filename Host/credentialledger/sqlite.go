package credentialledger

import (
	"context"
	"database/sql"
	"crypto/subtle"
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
	if version > 4 {
		return fmt.Errorf("unsupported credential ledger schema version %d", version)
	}
	if version == 0 {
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
		version = 1
	}
	if version == 1 {
		const provisioningSchema = `
CREATE TABLE credential_provisioning_attempts (
    installation_id TEXT NOT NULL,
    workload_id TEXT NOT NULL,
    purpose INTEGER NOT NULL,
    credential_ref TEXT NOT NULL,
    handle_hash BLOB NOT NULL UNIQUE CHECK (length(handle_hash) = 32),
    state TEXT NOT NULL CHECK (state IN ('active', 'invalidated')),
    created_at_ns INTEGER NOT NULL,
    expires_at_ns INTEGER NOT NULL,
    updated_at_ns INTEGER NOT NULL,
    CHECK (expires_at_ns > created_at_ns),
    PRIMARY KEY (installation_id, workload_id, purpose, credential_ref),
    FOREIGN KEY (installation_id, workload_id, purpose, credential_ref)
      REFERENCES credential_ownership(installation_id, workload_id, purpose, credential_ref)
);
CREATE INDEX credential_provisioning_attempts_expiry_idx
    ON credential_provisioning_attempts(state, expires_at_ns);
PRAGMA user_version = 2;
`
		if _, err := db.Exec(provisioningSchema); err != nil {
			return fmt.Errorf("migrate credential provisioning attempts: %w", err)
		}
		version = 2
	}
	if version == 2 {
		const wrapClaimSchema = `
CREATE TABLE credential_provisioning_wrap_claims (
    installation_id TEXT NOT NULL,
    workload_id TEXT NOT NULL,
    purpose INTEGER NOT NULL,
    credential_ref TEXT NOT NULL,
    operation_id TEXT NOT NULL CHECK (length(operation_id) BETWEEN 1 AND 128),
    request_fingerprint BLOB NOT NULL CHECK (length(request_fingerprint) = 32),
    created_at_ns INTEGER NOT NULL,
    PRIMARY KEY (installation_id, workload_id, purpose, credential_ref),
    FOREIGN KEY (installation_id, workload_id, purpose, credential_ref)
      REFERENCES credential_provisioning_attempts(installation_id, workload_id, purpose, credential_ref)
);
PRAGMA user_version = 3;
`
		if _, err := db.Exec(wrapClaimSchema); err != nil {
			return fmt.Errorf("migrate credential provisioning wrap claims: %w", err)
		}
		version = 3
	}
	if version == 3 {
		const idempotencySchema = `
CREATE TABLE credential_provisioning_idempotency (
    installation_id TEXT NOT NULL,
    workload_id TEXT NOT NULL,
    purpose INTEGER NOT NULL,
    request_hash BLOB NOT NULL CHECK (length(request_hash) = 32),
    request_fingerprint BLOB NOT NULL CHECK (length(request_fingerprint) = 32),
    credential_ref TEXT NOT NULL,
    created_at_ns INTEGER NOT NULL,
    PRIMARY KEY (installation_id, workload_id, purpose, request_hash),
    FOREIGN KEY (installation_id, workload_id, purpose, credential_ref)
      REFERENCES credential_ownership(installation_id, workload_id, purpose, credential_ref)
);
PRAGMA user_version = 4;
`
		if _, err := db.Exec(idempotencySchema); err != nil {
			return fmt.Errorf("migrate credential provisioning idempotency: %w", err)
		}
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


// CreatePendingWithAttempt atomically reserves the ownership tuple and stores
// only the hash of the one-time provisioning handle.
func (s *SQLiteStore) CreatePendingWithAttempt(ctx context.Context, key Key, handleHash [32]byte, expiresAt time.Time) (Record, error) {
	if s == nil || s.db == nil || !validKey(key) {
		return Record{}, ErrInvalidRecord
	}
	if zeroHandleHash(handleHash) {
		return Record{}, ErrInvalidProvisioningAttempt
	}
	now := time.Now().UTC()
	expiresAt = expiresAt.UTC()
	if !expiresAt.After(now) {
		return Record{}, ErrProvisioningAttemptExpired
	}
	if expiresAt.Sub(now) > MaxProvisioningAttemptTTL {
		return Record{}, ErrInvalidProvisioningAttempt
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Record{}, fmt.Errorf("begin credential provisioning reservation: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, "INSERT INTO credential_ownership (installation_id, workload_id, purpose, credential_ref, state, revision, created_at_ns, updated_at_ns) VALUES (?, ?, ?, ?, ?, 1, ?, ?) ON CONFLICT (installation_id, workload_id, purpose, credential_ref) DO NOTHING",
		key.InstallationID, key.WorkloadID, key.Purpose, key.CredentialRef, string(StatePending), now.UnixNano(), now.UnixNano())
	if err != nil { return Record{}, fmt.Errorf("create pending credential ownership: %w", err) }
	affected, err := result.RowsAffected()
	if err != nil { return Record{}, fmt.Errorf("read pending credential ownership result: %w", err) }
	if affected != 1 { return Record{}, ErrConflict }
	_, err = tx.ExecContext(ctx, "INSERT INTO credential_provisioning_attempts (installation_id, workload_id, purpose, credential_ref, handle_hash, state, created_at_ns, expires_at_ns, updated_at_ns) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		key.InstallationID, key.WorkloadID, key.Purpose, key.CredentialRef, handleHash[:], string(ProvisioningAttemptActive), now.UnixNano(), expiresAt.UnixNano(), now.UnixNano())
	if err != nil { return Record{}, fmt.Errorf("persist credential provisioning attempt: %w", err) }
	if err := tx.Commit(); err != nil { return Record{}, fmt.Errorf("commit credential provisioning reservation: %w", err) }
	return Record{Key: key, State: StatePending, Revision: 1, CreatedAt: now, UpdatedAt: now}, nil
}

// CreatePendingWithAttemptIdempotency atomically creates or reopens a
// pending attempt for a scoped request digest. A replay returns the original
// credential reference and rotates the handle hash, so a lost Begin response
// can be retried without persisting a bearer handle. The original expiry is
// never extended.
func (s *SQLiteStore) CreatePendingWithAttemptIdempotency(
	ctx context.Context,
	key Key,
	requestHash, fingerprint, handleHash [32]byte,
	expiresAt time.Time,
) (Record,time.Time,bool,error) {
	if s==nil || s.db==nil || !validKey(key) || zeroHandleHash(requestHash) || zeroHandleHash(fingerprint) || zeroHandleHash(handleHash) {
		return Record{},time.Time{},false,ErrInvalidRecord
	}
	now:=time.Now().UTC()
	expiresAt=expiresAt.UTC()
	if !expiresAt.After(now) || expiresAt.Sub(now)>MaxProvisioningAttemptTTL {
		return Record{},time.Time{},false,ErrInvalidProvisioningAttempt
	}
	tx,err:=s.db.BeginTx(ctx,nil)
	if err!=nil{return Record{},time.Time{},false,fmt.Errorf("begin idempotent provisioning reservation: %w",err)}
	defer func(){_ = tx.Rollback()}()

	var storedFingerprint []byte
	var ref string
	err=tx.QueryRowContext(ctx,`SELECT request_fingerprint,credential_ref
		FROM credential_provisioning_idempotency
		WHERE installation_id=? AND workload_id=? AND purpose=? AND request_hash=?`,
		key.InstallationID,key.WorkloadID,key.Purpose,requestHash[:]).Scan(&storedFingerprint,&ref)
	if err==nil {
		if len(storedFingerprint)!=32 || subtle.ConstantTimeCompare(storedFingerprint,fingerprint[:])!=1 {
			return Record{},time.Time{},false,ErrProvisioningIdempotencyConflict
		}
		key.CredentialRef=ref
		record,scanErr:=scanRecord(tx.QueryRowContext(ctx,selectRecord+`
			WHERE installation_id=? AND workload_id=? AND purpose=? AND credential_ref=?`,
			key.InstallationID,key.WorkloadID,key.Purpose,key.CredentialRef))
		if scanErr!=nil{return Record{},time.Time{},false,scanErr}
		if record.State!=StatePending{return record,time.Time{},false,nil}
		var storedHandle []byte
		var attemptState string
		var created,expiry,updated int64
		scanErr=tx.QueryRowContext(ctx,`SELECT handle_hash,state,created_at_ns,expires_at_ns,updated_at_ns
			FROM credential_provisioning_attempts WHERE installation_id=? AND workload_id=? AND purpose=? AND credential_ref=?`,
			key.InstallationID,key.WorkloadID,key.Purpose,key.CredentialRef).Scan(&storedHandle,&attemptState,&created,&expiry,&updated)
		if scanErr!=nil{return Record{},time.Time{},false,fmt.Errorf("read existing idempotent provisioning attempt: %w",scanErr)}
		existingExpiry:=time.Unix(0,expiry).UTC()
		if attemptState!=string(ProvisioningAttemptActive) || !now.Before(existingExpiry) {
			return record,existingExpiry,false,nil
		}
		if _,err:=tx.ExecContext(ctx,`UPDATE credential_provisioning_attempts
			SET handle_hash=?,updated_at_ns=? WHERE installation_id=? AND workload_id=? AND purpose=? AND credential_ref=? AND state=?`,
			handleHash[:],now.UnixNano(),key.InstallationID,key.WorkloadID,key.Purpose,key.CredentialRef,string(ProvisioningAttemptActive));err!=nil{
			return Record{},time.Time{},false,fmt.Errorf("rotate idempotent provisioning handle: %w",err)
		}
		if err:=tx.Commit();err!=nil{return Record{},time.Time{},false,fmt.Errorf("commit idempotent provisioning replay: %w",err)}
		return record,existingExpiry,true,nil
	}
	if !errors.Is(err,sql.ErrNoRows){return Record{},time.Time{},false,fmt.Errorf("lookup provisioning idempotency key: %w",err)}

	result,err:=tx.ExecContext(ctx,`INSERT INTO credential_ownership
		(installation_id,workload_id,purpose,credential_ref,state,revision,created_at_ns,updated_at_ns)
		VALUES(?,?,?,?,?,1,?,?) ON CONFLICT DO NOTHING`,
		key.InstallationID,key.WorkloadID,key.Purpose,key.CredentialRef,string(StatePending),now.UnixNano(),now.UnixNano())
	if err!=nil{return Record{},time.Time{},false,fmt.Errorf("create idempotent pending ownership: %w",err)}
	affected,err:=result.RowsAffected()
	if err!=nil || affected!=1{return Record{},time.Time{},false,ErrConflict}
	_,err=tx.ExecContext(ctx,`INSERT INTO credential_provisioning_attempts
		(installation_id,workload_id,purpose,credential_ref,handle_hash,state,created_at_ns,expires_at_ns,updated_at_ns)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		key.InstallationID,key.WorkloadID,key.Purpose,key.CredentialRef,handleHash[:],string(ProvisioningAttemptActive),now.UnixNano(),expiresAt.UnixNano(),now.UnixNano())
	if err!=nil{return Record{},time.Time{},false,fmt.Errorf("persist idempotent provisioning attempt: %w",err)}
	_,err=tx.ExecContext(ctx,`INSERT INTO credential_provisioning_idempotency
		(installation_id,workload_id,purpose,request_hash,request_fingerprint,credential_ref,created_at_ns)
		VALUES(?,?,?,?,?,?,?)`,
		key.InstallationID,key.WorkloadID,key.Purpose,requestHash[:],fingerprint[:],key.CredentialRef,now.UnixNano())
	if err!=nil{return Record{},time.Time{},false,fmt.Errorf("persist provisioning idempotency mapping: %w",err)}
	if err:=tx.Commit();err!=nil{return Record{},time.Time{},false,fmt.Errorf("commit idempotent provisioning reservation: %w",err)}
	return Record{Key:key,State:StatePending,Revision:1,CreatedAt:now,UpdatedAt:now},expiresAt,true,nil
}

// GetProvisioningAttempt validates the presented handle hash and expiry. The
// raw bearer handle is never persisted in the ledger.
func (s *SQLiteStore) GetProvisioningAttempt(ctx context.Context, key Key, handleHash [32]byte, now time.Time) (ProvisioningAttempt, error) {
	if s == nil || s.db == nil || !validKey(key) || zeroHandleHash(handleHash) {
		return ProvisioningAttempt{}, ErrInvalidProvisioningAttempt
	}
	var attempt ProvisioningAttempt
	var state string
	var storedHash []byte
	var created, expires, updated int64
	err := s.db.QueryRowContext(ctx, "SELECT handle_hash, state, created_at_ns, expires_at_ns, updated_at_ns FROM credential_provisioning_attempts WHERE installation_id=? AND workload_id=? AND purpose=? AND credential_ref=?",
		key.InstallationID, key.WorkloadID, key.Purpose, key.CredentialRef).
		Scan(&storedHash, &state, &created, &expires, &updated)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) { return ProvisioningAttempt{}, ErrProvisioningAttemptNotFound }
		return ProvisioningAttempt{}, fmt.Errorf("read credential provisioning attempt: %w", err)
	}
	if len(storedHash) != len(handleHash) || subtle.ConstantTimeCompare(storedHash, handleHash[:]) != 1 {
		return ProvisioningAttempt{}, ErrProvisioningAttemptNotFound
	}
	attempt.Key = key
	copy(attempt.HandleHash[:], storedHash)
	attempt.State = ProvisioningAttemptState(state)
	attempt.CreatedAt = time.Unix(0, created).UTC()
	attempt.ExpiresAt = time.Unix(0, expires).UTC()
	attempt.UpdatedAt = time.Unix(0, updated).UTC()
	if attempt.State != ProvisioningAttemptActive { return ProvisioningAttempt{}, ErrProvisioningAttemptInvalidated }
	if !now.Before(attempt.ExpiresAt) { return ProvisioningAttempt{}, ErrProvisioningAttemptExpired }
	return attempt, nil
}

// InvalidateProvisioningAttempt is idempotent and is used before activation,
// abort, or revocation. An absent/already-invalidated attempt is a no-op.
func (s *SQLiteStore) InvalidateProvisioningAttempt(ctx context.Context, key Key) error {
	if s == nil || s.db == nil || !validKey(key) { return ErrInvalidRecord }
	_, err := s.db.ExecContext(ctx, "UPDATE credential_provisioning_attempts SET state=?, updated_at_ns=? WHERE installation_id=? AND workload_id=? AND purpose=? AND credential_ref=? AND state=?",
		string(ProvisioningAttemptInvalidated), time.Now().UTC().UnixNano(), key.InstallationID, key.WorkloadID, key.Purpose, key.CredentialRef, string(ProvisioningAttemptActive))
	if err != nil { return fmt.Errorf("invalidate credential provisioning attempt: %w", err) }
	return nil
}

func zeroHandleHash(hash [32]byte) bool {
	var zero [32]byte
	return hash == zero
}



// ListExpiredProvisioningAttempts returns keys whose still-active attempt has
// passed its expiry. The caller must re-check lifecycle state before aborting.
func (s *SQLiteStore) ListAbandonedProvisioningRecords(ctx context.Context, now time.Time) ([]Key, error) {
	if s == nil || s.db == nil {
		return nil, ErrInvalidRecord
	}
	rows, err := s.db.QueryContext(ctx, "SELECT o.installation_id, o.workload_id, o.purpose, o.credential_ref FROM credential_ownership o LEFT JOIN credential_provisioning_attempts a ON a.installation_id=o.installation_id AND a.workload_id=o.workload_id AND a.purpose=o.purpose AND a.credential_ref=o.credential_ref WHERE o.state=? AND (a.state IS NULL OR a.state<>? OR a.expires_at_ns<=?) ORDER BY o.updated_at_ns",
		string(StatePending), string(ProvisioningAttemptActive), now.UTC().UnixNano())
	if err != nil {
		return nil, fmt.Errorf("list abandoned pending credential provisioning records: %w", err)
	}
	defer rows.Close()
	var keys []Key
	for rows.Next() {
		var key Key
		if err := rows.Scan(&key.InstallationID, &key.WorkloadID, &key.Purpose, &key.CredentialRef); err != nil {
			return nil, fmt.Errorf("scan abandoned pending credential provisioning record: %w", err)
		}
		if !validKey(key) {
			return nil, ErrInvalidRecord
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate abandoned pending credential provisioning records: %w", err)
	}
	return keys, nil
}


// ClaimProvisioningWrap durably binds one provisioning attempt to one logical
// wrap operation. Replays with the same operation ID and fingerprint are
// accepted; changing either value is rejected. The raw handle is never stored.
func (s *SQLiteStore) ClaimProvisioningWrap(ctx context.Context, key Key, handleHash [32]byte, now time.Time, operationID string, fingerprint [32]byte) error {
	if s == nil || s.db == nil || !validKey(key) || zeroHandleHash(handleHash) ||
		!validIdentifier(operationID, 128) || fingerprint == ([32]byte{}) {
		return ErrInvalidProvisioningAttempt
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil { return fmt.Errorf("begin provisioning wrap claim: %w", err) }
	defer func() { _ = tx.Rollback() }()
	var state string
	var storedHash []byte
	var expires int64
	err = tx.QueryRowContext(ctx, `SELECT handle_hash, state, expires_at_ns FROM credential_provisioning_attempts
WHERE installation_id=? AND workload_id=? AND purpose=? AND credential_ref=?`,
		key.InstallationID, key.WorkloadID, key.Purpose, key.CredentialRef).Scan(&storedHash, &state, &expires)
	if errors.Is(err, sql.ErrNoRows) { return ErrProvisioningAttemptNotFound }
	if err != nil { return fmt.Errorf("read provisioning attempt for wrap claim: %w", err) }
	if len(storedHash) != len(handleHash) || subtle.ConstantTimeCompare(storedHash, handleHash[:]) != 1 {
		return ErrProvisioningAttemptNotFound
	}
	if state != string(ProvisioningAttemptActive) { return ErrProvisioningAttemptInvalidated }
	if !now.Before(time.Unix(0, expires)) { return ErrProvisioningAttemptExpired }
	var existingOperation string
	var existingFingerprint []byte
	err = tx.QueryRowContext(ctx, `SELECT operation_id, request_fingerprint FROM credential_provisioning_wrap_claims
WHERE installation_id=? AND workload_id=? AND purpose=? AND credential_ref=?`,
		key.InstallationID, key.WorkloadID, key.Purpose, key.CredentialRef).Scan(&existingOperation, &existingFingerprint)
	if err == nil {
		if existingOperation != operationID || len(existingFingerprint) != len(fingerprint) ||
			subtle.ConstantTimeCompare(existingFingerprint, fingerprint[:]) != 1 {
			return ErrInvalidProvisioningAttempt
		}
		return tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) { return fmt.Errorf("read existing provisioning wrap claim: %w", err) }
	_, err = tx.ExecContext(ctx, `INSERT INTO credential_provisioning_wrap_claims
(installation_id, workload_id, purpose, credential_ref, operation_id, request_fingerprint, created_at_ns)
VALUES (?, ?, ?, ?, ?, ?, ?)`,
		key.InstallationID, key.WorkloadID, key.Purpose, key.CredentialRef, operationID, fingerprint[:], now.UTC().UnixNano())
	if err != nil { return fmt.Errorf("persist provisioning wrap claim: %w", err) }
	if err := tx.Commit(); err != nil { return fmt.Errorf("commit provisioning wrap claim: %w", err) }
	return nil
}
