package main

import (
	"context"
	"errors"
	"fmt"

	"pride-ai-module/configuration"
)

type bootstrapCredentialCleanup func(context.Context, string) error

// rollbackInitialConfiguration removes a just-created configuration after
// bootstrap selection fails. Credential cleanup is delegated to the same
// authority that created the credential: Host revocation in Host-backed mode,
// or the explicit legacy service in compatibility mode.
func rollbackInitialConfiguration(
	configurations configuration.ConfigurationStore,
	created configuration.AIConfiguration,
	cause error,
	cleanupCredential bootstrapCredentialCleanup,
) error {
	if configurations == nil {
		return errors.Join(cause, errors.New("configuration store is nil during bootstrap rollback"))
	}

	cleanupCtx := context.Background()
	if err := configurations.Delete(cleanupCtx, created.Ref); err != nil {
		return errors.Join(
			cause,
			fmt.Errorf("rollback initial AI configuration %q: %w", created.Ref, err),
		)
	}

	if created.CredentialRef == "" {
		return cause
	}
	if cleanupCredential == nil {
		return errors.Join(
			cause,
			fmt.Errorf("credential cleanup is unavailable while rolling back credential %q", created.CredentialRef),
		)
	}
	if err := cleanupCredential(cleanupCtx, created.CredentialRef); err != nil {
		return errors.Join(
			cause,
			fmt.Errorf("rollback initial AI credential %q: %w", created.CredentialRef, err),
		)
	}

	return cause
}
