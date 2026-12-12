package configuration

import (
	"context"
	"errors"
	"fmt"

	"pride-ai-module/credential"
)

// ConfigurationInvalidator retires provider clients associated with one
// configuration after its effective credential changes.
type ConfigurationInvalidator interface {
	InvalidateConfiguration(configurationRef string) error
}

type CredentialRotationService struct {
	store             ConfigurationStore
	credentials       *credential.Service
	invalidator       ConfigurationInvalidator
}

func NewCredentialRotationService(
	store ConfigurationStore,
	credentials *credential.Service,
	invalidator ConfigurationInvalidator,
) *CredentialRotationService {
	return &CredentialRotationService{
		store: store,
		credentials: credentials,
		invalidator: invalidator,
	}
}

// Rotate creates a fresh credential reference and atomically moves exactly one
// configuration from expectedCredentialRef to it. The old credential is never
// deleted because it may be shared by other configurations.
func (s *CredentialRotationService) Rotate(
	ctx context.Context,
	configurationRef string,
	expectedCredentialRef string,
	newSecret []byte,
) (AIConfiguration, error) {
	if s == nil || s.store == nil {
		return AIConfiguration{}, errors.New("credential rotation configuration store must not be nil")
	}
	if s.credentials == nil {
		return AIConfiguration{}, errors.New("credential rotation credential service must not be nil")
	}
	if ctx == nil {
		return AIConfiguration{}, errors.New("credential rotation context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return AIConfiguration{}, err
	}
	if configurationRef == "" {
		return AIConfiguration{}, ErrConfigurationRefNotFound
	}
	if expectedCredentialRef == "" {
		return AIConfiguration{}, errors.New("expected credential reference must not be empty")
	}
	if len(newSecret) == 0 {
		return AIConfiguration{}, errors.New("new credential secret must not be empty")
	}

	current, err := s.store.GetByRef(ctx, configurationRef)
	if err != nil {
		return AIConfiguration{}, err
	}
	if current.CredentialRef != expectedCredentialRef {
		return AIConfiguration{}, ErrCredentialReferenceConflict
	}

	newRef, err := s.credentials.Create(ctx, newSecret)
	if err != nil {
		return AIConfiguration{}, fmt.Errorf("create rotated credential: %w", err)
	}

	if err := s.store.ReplaceCredentialRef(ctx, configurationRef, expectedCredentialRef, newRef); err != nil {
		if cleanupErr := s.credentials.Delete(context.Background(), newRef); cleanupErr != nil {
			return AIConfiguration{}, errors.Join(
				fmt.Errorf("replace configuration credential reference: %w", err),
				fmt.Errorf("rollback rotated credential %q: %w", newRef, cleanupErr),
			)
		}
		return AIConfiguration{}, fmt.Errorf("replace configuration credential reference: %w", err)
	}

	updated, err := s.store.GetByRef(ctx, configurationRef)
	if err != nil {
		return AIConfiguration{}, fmt.Errorf("read configuration after credential rotation: %w", err)
	}
	if s.invalidator != nil {
		if err := s.invalidator.InvalidateConfiguration(configurationRef); err != nil {
			// The configuration now references the new credential. Retain it;
			// deleting it would create a dangling reference.
			return updated, fmt.Errorf("invalidate provider clients after credential rotation: %w", err)
		}
	}
	return updated, nil
}
