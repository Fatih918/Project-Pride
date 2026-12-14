package credential

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

type provisioningEnvelopeKeyStub struct {
	calls int
	ref, handle, operationID string
	dek []byte
}
func (s *provisioningEnvelopeKeyStub) WrapDEK(context.Context, string, []byte) (WrappedCredentialDEK, error) {
	return WrappedCredentialDEK{}, errors.New("normal wrap must not be called during provisioning")
}
func (s *provisioningEnvelopeKeyStub) UnwrapDEK(context.Context, string, string, []byte, []byte) ([]byte, error) {
	return nil, errors.New("unwrap must not be called during provisioning")
}
func (s *provisioningEnvelopeKeyStub) WrapProvisioningDEK(_ context.Context, ref string, dek []byte, handle, operationID string) (WrappedCredentialDEK, error) {
	s.calls++
	s.ref, s.handle, s.operationID = ref, handle, operationID
	s.dek = append([]byte(nil), dek...)
	return WrappedCredentialDEK{
		KeyID: "host-key-1",
		Nonce: bytes.Repeat([]byte{0x11}, credentialEnvelopeV1NonceSize),
		Ciphertext: bytes.Repeat([]byte{0x22}, credentialEnvelopeV1WrappedDEKSize),
	}, nil
}

func TestEncryptedStoreCreateForProvisioningUsesHostWrapAndAtomicInsert(t *testing.T) {
	ctx := context.Background()
	raw := NewMemoryStore()
	keys := &provisioningEnvelopeKeyStub{}
	encryptor, err := NewEnvelopeV1Encryptor(keys)
	if err != nil { t.Fatal(err) }
	store := NewEnvelopeEncryptedStore(raw, encryptor)
	dek := bytes.Repeat([]byte{0x33}, credentialEnvelopeV1DEKSize)
	if err := store.CreateForProvisioning(ctx, "cred_host_issued", []byte("secret"), dek, "handle-1", "operation-1"); err != nil {
		t.Fatal(err)
	}
	if keys.calls != 1 || keys.ref != "cred_host_issued" || keys.handle != "handle-1" || keys.operationID != "operation-1" || !bytes.Equal(keys.dek, dek) {
		t.Fatalf("Host provisioning wrap identity mismatch: %#v", keys)
	}
	stored, err := raw.Get(ctx, "cred_host_issued")
	if err != nil { t.Fatal(err) }
	if bytes.Equal(stored.Value, []byte("secret")) { t.Fatal("plaintext was persisted") }
	if _, err := ParseCredentialEnvelopeV1(stored.Value); err != nil { t.Fatalf("stored payload is not Envelope v1: %v", err) }
}

func TestEncryptedStoreCreateForProvisioningNeverOverwrites(t *testing.T) {
	ctx := context.Background()
	raw := NewMemoryStore()
	if err := raw.Set(ctx, Credential{Ref: "cred_collision", Value: []byte("original-ciphertext")}); err != nil { t.Fatal(err) }
	keys := &provisioningEnvelopeKeyStub{}
	encryptor, _ := NewEnvelopeV1Encryptor(keys)
	store := NewEnvelopeEncryptedStore(raw, encryptor)
	err := store.CreateForProvisioning(ctx, "cred_collision", []byte("secret"), bytes.Repeat([]byte{1}, 32), "handle", "operation")
	if !errors.Is(err, ErrAlreadyExists) { t.Fatalf("error = %v, want ErrAlreadyExists", err) }
	stored, err := raw.Get(ctx, "cred_collision")
	if err != nil { t.Fatal(err) }
	if string(stored.Value) != "original-ciphertext" { t.Fatal("collision overwrote existing payload") }
}

func TestEncryptedStoreCreateForProvisioningRequiresCreateOnlyBackend(t *testing.T) {
	encryptor, _ := NewEnvelopeV1Encryptor(&provisioningEnvelopeKeyStub{})
	store := NewEnvelopeEncryptedStore(storeWithoutCreateOnly{NewMemoryStore()}, encryptor)
	err := store.CreateForProvisioning(context.Background(), "cred_ref", []byte("secret"), bytes.Repeat([]byte{1}, 32), "handle", "operation")
	if !errors.Is(err, ErrCredentialKeyUnavailable) { t.Fatalf("error = %v", err) }
}

type storeWithoutCreateOnly struct { Store }
