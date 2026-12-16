package configuration

import (
	"context"
	"errors"
	"fmt"
	"time"

	"pride-ai-module/credential"
)

// ConfigurationInvalidator retires provider clients associated with one
// configuration after its effective credential changes.
type ConfigurationInvalidator interface {
	InvalidateConfiguration(configurationRef string) error
}

// CredentialRotationProvisioner creates Host-owned credentials and revokes
// newly provisioned credentials when a compare-and-swap replacement fails.
type CredentialRotationProvisioner interface {
	Create(context.Context, []byte) (string, error)
	RevokeCredential(context.Context, string) error
}

type CredentialRotationService struct {
	store       ConfigurationStore
	credentials *credential.Service
	provisioner CredentialRotationProvisioner
	invalidator ConfigurationInvalidator
}

// NewCredentialRotationService retains the legacy credential-store path for
// explicit development/test compositions.
func NewCredentialRotationService(
	store ConfigurationStore,
	credentials *credential.Service,
	invalidator ConfigurationInvalidator,
) *CredentialRotationService {
	return &CredentialRotationService{
		store: store, credentials: credentials, invalidator: invalidator,
	}
}

// NewCredentialRotationServiceWithProvisioner makes Host-issued provisioning
// the credential creation and compensation authority for rotation.
func NewCredentialRotationServiceWithProvisioner(
	store ConfigurationStore,
	provisioner CredentialRotationProvisioner,
	invalidator ConfigurationInvalidator,
) *CredentialRotationService {
	return &CredentialRotationService{
		store: store, provisioner: provisioner, invalidator: invalidator,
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
	if s.credentials == nil && s.provisioner == nil {
		return AIConfiguration{}, errors.New("credential rotation provisioner must not be nil")
	}
	if s.invalidator == nil {
		return AIConfiguration{}, errors.New("credential rotation invalidator must not be nil")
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

	newRef, err := s.createCredential(ctx, newSecret)
	if err != nil {
		createErr := fmt.Errorf("create rotated credential: %w", err)
		if newRef != "" {
			if cleanupErr := s.revokeOrDelete(newRef); cleanupErr != nil {
				return AIConfiguration{}, errors.Join(createErr, fmt.Errorf("revoke partially provisioned credential %q: %w", newRef, cleanupErr))
			}
		}
		return AIConfiguration{}, createErr
	}
	if newRef == "" {
		return AIConfiguration{}, errors.New("credential rotation provisioner returned an empty reference")
	}

	if err := s.store.ReplaceCredentialRef(ctx, configurationRef, expectedCredentialRef, newRef); err != nil {
		cleanupErr := s.revokeOrDelete(newRef)
		if cleanupErr != nil {
			return AIConfiguration{}, errors.Join(
				fmt.Errorf("replace configuration credential reference: %w", err),
				fmt.Errorf("rollback rotated credential %q: %w", newRef, cleanupErr),
			)
		}
		return AIConfiguration{}, fmt.Errorf("replace configuration credential reference: %w", err)
	}

	updated := current
	updated.CredentialRef = newRef
	if err := s.invalidator.InvalidateConfiguration(configurationRef); err != nil {
		// The configuration now references the new credential. Retain it;
		// deleting it would create a dangling reference.
		return updated, fmt.Errorf("invalidate provider clients after credential rotation: %w", err)
	}
	return updated, nil
}

func (s *CredentialRotationService) createCredential(ctx context.Context, secret []byte) (string, error) {
	if s.provisioner != nil {
		return s.provisioner.Create(ctx, secret)
	}
	return s.credentials.Create(ctx, secret)
}

func (s *CredentialRotationService) revokeOrDelete(ref string) error {
	if s.provisioner != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return s.provisioner.RevokeCredential(ctx, ref)
	}
	return s.credentials.Delete(context.Background(), ref)
}
