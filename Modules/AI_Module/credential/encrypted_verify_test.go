package credential

import (
	"context"
	"errors"
	"testing"
)

type verificationEncryptor struct {
	envelope []byte
}

func (e verificationEncryptor) EncryptCredential(context.Context, string, []byte) ([]byte, error) {
	return append([]byte(nil), e.envelope...), nil
}

func (verificationEncryptor) DecryptCredential(context.Context, string, []byte) ([]byte, error) {
	return nil, errors.New("decrypt must not be called during verification")
}

func validVerificationEnvelope(t *testing.T) []byte {
	t.Helper()
	envelope, err := marshalCredentialEnvelopeV1(CredentialEnvelopeV1{
		KeyID:             "host-key-1",
		PayloadNonce:      make([]byte, credentialEnvelopeV1NonceSize),
		WrappedDEKNonce:   make([]byte, credentialEnvelopeV1NonceSize),
		WrappedDEK:        make([]byte, credentialEnvelopeV1WrappedDEKSize),
		PayloadCiphertext: make([]byte, credentialEnvelopeV1TagSize),
	})
	if err != nil {
		t.Fatal(err)
	}
	return envelope
}

func TestEncryptedStoreVerifyPayloadChecksStoredEnvelopeWithoutDecrypt(t *testing.T) {
	ctx := context.Background()
	raw := NewMemoryStore()
	encrypted := NewEnvelopeEncryptedStore(raw, verificationEncryptor{envelope: validVerificationEnvelope(t)})
	if err := encrypted.Set(ctx, Credential{Ref: "cred_verify", Value: []byte("secret")}); err != nil {
		t.Fatal(err)
	}
	if err := encrypted.VerifyPayload(ctx, "cred_verify"); err != nil {
		t.Fatalf("verify valid stored envelope: %v", err)
	}
}

func TestEncryptedStoreVerifyPayloadRejectsMissingAndMalformedRecords(t *testing.T) {
	ctx := context.Background()
	raw := NewMemoryStore()
	encrypted := NewEnvelopeEncryptedStore(raw, verificationEncryptor{envelope: []byte("not-an-envelope")})

	if err := encrypted.VerifyPayload(ctx, "cred_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing payload error = %v, want ErrNotFound", err)
	}
	if err := encrypted.Set(ctx, Credential{Ref: "cred_bad", Value: []byte("secret")}); err != nil {
		t.Fatal(err)
	}
	if err := encrypted.VerifyPayload(ctx, "cred_bad"); !errors.Is(err, ErrInvalidCredentialEnvelope) {
		t.Fatalf("malformed payload error = %v, want ErrInvalidCredentialEnvelope", err)
	}
}

func TestEncryptedStoreVerifyPayloadFailsClosedForLegacyEncryptor(t *testing.T) {
	encryptor, err := NewAESGCMEncryptor(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	store := NewEncryptedStore(NewMemoryStore(), encryptor)
	if err := store.VerifyPayload(context.Background(), "cred_legacy"); !errors.Is(err, ErrUnsupportedCredentialEnvelope) {
		t.Fatalf("legacy verification error = %v, want ErrUnsupportedCredentialEnvelope", err)
	}
}
