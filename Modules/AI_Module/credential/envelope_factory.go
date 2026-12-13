package credential

import (
	"bytes"
	"context"
	"errors"
	"fmt"
)

var ErrCredentialMigrationRequired = errors.New("credential records require explicit migration to envelope v1")

// NewSQLiteEnvelopeEncryptedStore opens an Envelope v1 credential store.
// It refuses to open a database containing legacy or malformed records;
// migration is an explicit operation and is never attempted implicitly.
func NewSQLiteEnvelopeEncryptedStore(
	ctx context.Context,
	dsn string,
	keys EnvelopeKeyProvider,
) (*EncryptedStore, *SQLiteStore, error) {
	if keys == nil {
		return nil, nil, fmt.Errorf("credential envelope key provider must not be nil")
	}
	if ctx == nil {
		return nil, nil, fmt.Errorf("context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	encryptor, err := NewEnvelopeV1Encryptor(keys)
	if err != nil {
		return nil, nil, fmt.Errorf("create credential envelope encryptor: %w", err)
	}
	sqliteStore, err := NewSQLiteStore(ctx, dsn)
	if err != nil {
		return nil, nil, fmt.Errorf("create credential sqlite store: %w", err)
	}
	if err := sqliteStore.validateEnvelopeV1Records(ctx); err != nil {
		_ = sqliteStore.Close()
		return nil, nil, err
	}
	return NewEnvelopeEncryptedStore(sqliteStore, encryptor), sqliteStore, nil
}

func (s *SQLiteStore) validateEnvelopeV1Records(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("credential sqlite store must not be nil")
	}
	rows, err := s.db.QueryContext(ctx, "SELECT ref, value FROM credentials ORDER BY ref")
	if err != nil {
		return fmt.Errorf("inspect credential envelope formats: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var ref string
		var value []byte
		if err := rows.Scan(&ref, &value); err != nil {
			return fmt.Errorf("read credential envelope metadata: %w", err)
		}
		if len(value) < len(credentialEnvelopeV1Magic) ||
			!bytes.Equal(value[:len(credentialEnvelopeV1Magic)], credentialEnvelopeV1Magic) {
			return fmt.Errorf("%w: credential %q is not Envelope v1", ErrCredentialMigrationRequired, ref)
		}
		if _, err := ParseCredentialEnvelopeV1(value); err != nil {
			return fmt.Errorf("validate credential %q envelope: %w", ref, err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate credential envelope records: %w", err)
	}
	return nil
}
