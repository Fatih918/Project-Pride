package main

import (
	"context"
	"errors"
	"fmt"

	"pride-ai-module/configuration"
	"pride-ai-module/credential"
)

// rollbackInitialConfiguration removes a just-created configuration after
// bootstrap selection fails. The credential is deleted only after the
// configuration reference has been removed successfully.
func rollbackInitialConfiguration(
	configurations configuration.ConfigurationStore,
	credentials *credential.Service,
	created configuration.AIConfiguration,
	cause error,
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
	if credentials == nil {
		return errors.Join(
			cause,
			fmt.Errorf("credential service is nil while rolling back credential %q", created.CredentialRef),
		)
	}
	if err := credentials.Delete(cleanupCtx, created.CredentialRef); err != nil {
		return errors.Join(
			cause,
			fmt.Errorf("rollback initial AI credential %q: %w", created.CredentialRef, err),
		)
	}

	return cause
}
