package configuration

import (
	"context"
	"errors"
	"fmt"

	"pride-ai-module/credential"
)

var ErrCredentialReferenceConflict = errors.New("AI configuration credential reference changed")

// ReplaceCredentialRef atomically changes the credential reference only when
// the configuration still points at expectedCredentialRef. The new credential
// must already exist. Implementations must provide compare-and-swap semantics.
func (s *SQLiteStore) ReplaceCredentialRef(
	ctx context.Context,
	configurationRef string,
	expectedCredentialRef string,
	newCredentialRef string,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.db == nil {
		return errors.New("configuration sqlite store must not be nil")
	}
	if configurationRef == "" {
		return ErrConfigurationRefNotFound
	}
	if newCredentialRef == "" {
		return credential.ErrNotFound
	}

	credentialsExist, err := s.tableExists(ctx, "credentials")
	if err != nil {
		return fmt.Errorf("inspect credential store: %w", err)
	}
	if !credentialsExist {
		return credential.ErrNotFound
	}

	const update = `
	UPDATE ai_configurations
	SET credential_ref = ?
	WHERE ref = ?
	AND credential_ref = ?
	AND EXISTS (
		SELECT 1 FROM credentials WHERE ref = ?
	);
	`
	result, err := s.db.ExecContext(ctx, update,
		newCredentialRef, configurationRef, expectedCredentialRef, newCredentialRef)
	if err != nil {
		return fmt.Errorf("replace AI configuration credential reference: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect replaced AI configuration credential reference: %w", err)
	}
	if affected == 1 {
		return nil
	}

	current, err := s.GetByRef(ctx, configurationRef)
	if err != nil {
		return err
	}
	if current.CredentialRef != expectedCredentialRef {
		return ErrCredentialReferenceConflict
	}
	return credential.ErrNotFound
}

func (s *MemoryStore) ReplaceCredentialRef(
	ctx context.Context,
	configurationRef string,
	expectedCredentialRef string,
	newCredentialRef string,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil {
		return errors.New("configuration store must not be nil")
	}
	if configurationRef == "" {
		return ErrConfigurationRefNotFound
	}
	if newCredentialRef == "" {
		return credential.ErrNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	current, ok := s.configurations[configurationRef]
	if !ok {
		return ErrConfigurationRefNotFound
	}
	if current.CredentialRef != expectedCredentialRef {
		return ErrCredentialReferenceConflict
	}

	// MemoryStore has no credential-store dependency. Credential existence is
	// validated by the rotation service before this compare-and-swap operation.
	current.CredentialRef = newCredentialRef
	s.configurations[configurationRef] = current
	if s.active != nil && s.active.Ref == configurationRef {
		active := current
		s.active = &active
	}
	return nil
}
