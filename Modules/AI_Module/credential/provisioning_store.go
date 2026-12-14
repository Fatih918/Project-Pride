package credential

import (
	"context"
	"fmt"
)

type provisioningCredentialEncryptor interface {
	EncryptCredentialForProvisioning(
		ctx context.Context,
		credentialRef string,
		plaintext []byte,
		dek []byte,
		handle string,
		operationID string,
	) ([]byte, error)
}

// CreateForProvisioning encrypts a payload using the pending Host attempt and
// inserts it atomically without replacing an existing reference.
func (s *EncryptedStore) CreateForProvisioning(
	ctx context.Context,
	ref string,
	secret []byte,
	dek []byte,
	handle string,
	operationID string,
) error {
	if ctx == nil {
		return fmt.Errorf("%w: context must not be nil", ErrInvalidCredentialEnvelope)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.storage == nil || s.credentialEncryptor == nil {
		return ErrCredentialKeyUnavailable
	}
	if err := validateCredentialRef(ref); err != nil {
		return err
	}
	if len(secret) == 0 || len(dek) != credentialEnvelopeV1DEKSize || handle == "" || operationID == "" {
		return ErrInvalidCredentialEnvelope
	}
	createOnly, ok := s.storage.(CreateOnlyStore)
	if !ok {
		return fmt.Errorf("%w: backing store does not support atomic create-only writes", ErrCredentialKeyUnavailable)
	}
	encryptor, ok := s.credentialEncryptor.(provisioningCredentialEncryptor)
	if !ok {
		return fmt.Errorf("%w: provisioning envelope encryption is unavailable", ErrCredentialKeyUnavailable)
	}
	ciphertext, err := encryptor.EncryptCredentialForProvisioning(ctx, ref, secret, dek, handle, operationID)
	if err != nil {
		return fmt.Errorf("encrypt credential for Host provisioning: %w", err)
	}
	defer clear(ciphertext)
	if err := createOnly.SetIfAbsent(ctx, Credential{Ref: ref, Value: ciphertext}); err != nil {
		return fmt.Errorf("persist Host-provisioned credential payload: %w", err)
	}
	return nil
}
