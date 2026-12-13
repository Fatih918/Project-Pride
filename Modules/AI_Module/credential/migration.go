package credential

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
)

var ErrCredentialMigrationConflict = errors.New("credential changed during envelope migration")

type CredentialMigrationReport struct {
	Scanned        int
	Migrated       int
	AlreadyEnvelope int
}

// MigrateSQLiteCredentialsToEnvelopeV1 migrates legacy AES-GCM records to
// Envelope v1. The operation is resumable: records already migrated are
// validated and skipped on subsequent runs. Each replacement is guarded by
// a ciphertext compare-and-swap so concurrent updates are never overwritten.
//
// The caller must stop all AI Module writers and take a verified database
// backup before running migration. Compare-and-swap is a final safety guard,
// not a substitute for an offline migration window.
func MigrateSQLiteCredentialsToEnvelopeV1(
	ctx context.Context,
	store *SQLiteStore,
	legacy Encryptor,
	target CredentialBoundEncryptor,
	batchSize int,
) (CredentialMigrationReport, error) {
	var report CredentialMigrationReport
	if ctx == nil {
		return report, fmt.Errorf("context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if store == nil || store.db == nil {
		return report, fmt.Errorf("credential sqlite store must not be nil")
	}
	if legacy == nil {
		return report, fmt.Errorf("legacy credential encryptor must not be nil")
	}
	if target == nil {
		return report, fmt.Errorf("target credential encryptor must not be nil")
	}
	if batchSize < 1 || batchSize > 1000 {
		return report, fmt.Errorf("migration batch size must be between 1 and 1000")
	}

	var cursor string
	firstBatch := true
	for {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		records, err := store.readMigrationBatch(ctx, cursor, firstBatch, batchSize)
		if err != nil {
			return report, err
		}
		if len(records) == 0 {
			return report, nil
		}
		firstBatch = false

		for _, record := range records {
			if err := ctx.Err(); err != nil {
				return report, err
			}
			report.Scanned++
			cursor = record.Ref

			if bytes.HasPrefix(record.Value, credentialEnvelopeV1Magic) {
				if _, err := ParseCredentialEnvelopeV1(record.Value); err != nil {
					return report, fmt.Errorf("validate existing Envelope v1 credential: %w", err)
				}
				report.AlreadyEnvelope++
				continue
			}

			plaintext, err := legacy.Decrypt(ctx, record.Value)
			if err != nil {
				return report, fmt.Errorf("decrypt legacy credential ciphertext: %w", err)
			}
			envelope, encryptErr := target.EncryptCredential(ctx, record.Ref, plaintext)
			if encryptErr != nil {
				clear(plaintext)
				return report, fmt.Errorf("encrypt credential for Envelope v1: %w", encryptErr)
			}
			verified, verifyErr := target.DecryptCredential(ctx, record.Ref, envelope)
			if verifyErr != nil {
				clear(plaintext)
				clear(envelope)
				return report, fmt.Errorf("verify migrated credential envelope: %w", verifyErr)
			}
			matches := bytes.Equal(verified, plaintext)
			clear(verified)
			clear(plaintext)
			if !matches {
				clear(envelope)
				return report, errors.New("migrated credential envelope failed plaintext verification")
			}
			if _, err := ParseCredentialEnvelopeV1(envelope); err != nil {
				clear(envelope)
				return report, fmt.Errorf("target encryptor returned an invalid Envelope v1 record: %w", err)
			}
			if err := store.compareAndSwapValue(ctx, record.Ref, record.Value, envelope); err != nil {
				clear(envelope)
				return report, err
			}
			clear(envelope)
			report.Migrated++
		}
		if len(records) < batchSize {
			return report, nil
		}
	}
}

type credentialMigrationRecord struct {
	Ref   string
	Value []byte
}

func (s *SQLiteStore) readMigrationBatch(
	ctx context.Context,
	cursor string,
	firstBatch bool,
	limit int,
) ([]credentialMigrationRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("credential sqlite store must not be nil")
	}
	var (
		rows *sql.Rows
		err  error
	)
	if firstBatch {
		rows, err = s.db.QueryContext(ctx,
			"SELECT ref, value FROM credentials ORDER BY ref LIMIT ?", limit)
	} else {
		rows, err = s.db.QueryContext(ctx,
			"SELECT ref, value FROM credentials WHERE ref > ? ORDER BY ref LIMIT ?", cursor, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("read credential migration batch: %w", err)
	}
	defer rows.Close()

	records := make([]credentialMigrationRecord, 0, limit)
	for rows.Next() {
		var record credentialMigrationRecord
		if err := rows.Scan(&record.Ref, &record.Value); err != nil {
			return nil, fmt.Errorf("scan credential migration record: %w", err)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate credential migration batch: %w", err)
	}
	return records, nil
}

func (s *SQLiteStore) compareAndSwapValue(
	ctx context.Context,
	ref string,
	expected, replacement []byte,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx,
		"UPDATE credentials SET value = ? WHERE ref = ? AND value = ?",
		replacement, ref, expected)
	if err != nil {
		return fmt.Errorf("replace migrated credential ciphertext: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect migrated credential update: %w", err)
	}
	if affected != 1 {
		return ErrCredentialMigrationConflict
	}
	return nil
}
