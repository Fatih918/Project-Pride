package credential

import (
	"context"
	"fmt"
	"io"
)

// ProvisioningEnvelopeKeyProvider is a deliberately narrow extension to the
// normal envelope key provider. It permits initial wrapping only; it does not
// expose provisioning unwrap or any ownership mutation operation.
type ProvisioningEnvelopeKeyProvider interface {
	WrapProvisioningDEK(ctx context.Context, credentialRef string, dek []byte, handle, operationID string) (WrappedCredentialDEK, error)
}

// EncryptCredentialForProvisioning creates the first envelope for a pending
// Host ownership record. The handle and operation ID must come from the Host
// provisioning workflow; this method cannot create or activate ownership.
func (e *EnvelopeV1Encryptor) EncryptCredentialForProvisioning(
	ctx context.Context,
	credentialRef string,
	plaintext []byte,
	handle string,
	operationID string,
) ([]byte, error) {
	if err := ctx.Err(); err != nil { return nil, err }
	if err := validateCredentialRef(credentialRef); err != nil { return nil, err }
	if handle == "" || operationID == "" { return nil, fmt.Errorf("%w: provisioning context is required", ErrInvalidCredentialEnvelope) }
	if len(plaintext)+credentialEnvelopeV1HeaderSize+1+credentialEnvelopeV1WrappedDEKSize+credentialEnvelopeV1TagSize > credentialEnvelopeV1MaxSize {
		return nil, fmt.Errorf("%w: plaintext exceeds maximum envelope size", ErrInvalidCredentialEnvelope)
	}
	provider, ok := e.keys.(ProvisioningEnvelopeKeyProvider)
	if !ok { return nil, fmt.Errorf("%w: provisioning key provider is unavailable", ErrCredentialKeyUnavailable) }

	dek := make([]byte, credentialEnvelopeV1DEKSize)
	defer clear(dek)
	if _, err := io.ReadFull(e.random, dek); err != nil { return nil, fmt.Errorf("generate credential DEK: %w", err) }
	payloadNonce := make([]byte, credentialEnvelopeV1NonceSize)
	if _, err := io.ReadFull(e.random, payloadNonce); err != nil { return nil, fmt.Errorf("generate payload nonce: %w", err) }

	wrapped, err := provider.WrapProvisioningDEK(ctx, credentialRef, dek, handle, operationID)
	if err != nil { return nil, fmt.Errorf("%w: provisioning wrap credential DEK: %v", ErrCredentialKeyUnavailable, err) }
	if err := validateKeyID(wrapped.KeyID); err != nil { return nil, err }
	if len(wrapped.Nonce) != credentialEnvelopeV1NonceSize || len(wrapped.Ciphertext) != credentialEnvelopeV1WrappedDEKSize {
		return nil, fmt.Errorf("%w: Host returned invalid wrapped DEK fields", ErrInvalidCredentialEnvelope)
	}
	payloadAAD := credentialEnvelopeV1AAD("PRIDE-CREDENTIAL-PAYLOAD", credentialEnvelopeV1Version, credentialEnvelopeV1SuiteAESGCM, wrapped.KeyID, credentialRef)
	payloadAEAD, err := newAES256GCM(dek)
	if err != nil { return nil, err }
	payloadCiphertext := payloadAEAD.Seal(nil, payloadNonce, plaintext, payloadAAD)
	return marshalCredentialEnvelopeV1(CredentialEnvelopeV1{
		KeyID: wrapped.KeyID,
		PayloadNonce: payloadNonce,
		WrappedDEKNonce: wrapped.Nonce,
		WrappedDEK: wrapped.Ciphertext,
		PayloadCiphertext: payloadCiphertext,
	})
}
