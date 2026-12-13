package credential

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

type factoryEnvelopeKeyProvider struct {
	key []byte
}

func (p factoryEnvelopeKeyProvider) WrapDEK(_ context.Context, _ string, dek []byte) (WrappedCredentialDEK, error) {
	return WrappedCredentialDEK{KeyID: "factory-host-key", Nonce: bytes.Repeat([]byte{0x11}, 12), Ciphertext: append(append([]byte(nil), dek...), bytes.Repeat([]byte{0x22}, 16)...)}, nil
}

func (p factoryEnvelopeKeyProvider) UnwrapDEK(_ context.Context, _ string, _ string, _ []byte, wrapped []byte) ([]byte, error) {
	if len(wrapped) != 48 {
		return nil, ErrInvalidCredentialEnvelope
	}
	return append([]byte(nil), wrapped[:32]...), nil
}

func TestNewSQLiteEnvelopeEncryptedStoreUsesHostProvider(t *testing.T) {
	ctx := context.Background()
	provider := factoryEnvelopeKeyProvider{}
	store, db, err := NewSQLiteEnvelopeEncryptedStore(ctx, "file:host-envelope-factory?mode=memory&cache=shared", provider)
	if err != nil {
		t.Fatalf("NewSQLiteEnvelopeEncryptedStore() error = %v", err)
	}
	defer db.Close()

	want := Credential{Ref: "credential-host-backed", Value: []byte("secret-value")}
	if err := store.Set(ctx, want); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	got, err := store.Get(ctx, want.Ref)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if !bytes.Equal(got.Value, want.Value) {
		t.Fatalf("decrypted value = %q, want %q", got.Value, want.Value)
	}
	raw, err := db.Get(ctx, want.Ref)
	if err != nil {
		t.Fatalf("raw Get() error = %v", err)
	}
	if bytes.Equal(raw.Value, want.Value) || !bytes.HasPrefix(raw.Value, credentialEnvelopeV1Magic) {
		t.Fatal("factory did not persist an Envelope v1 ciphertext")
	}
}

func TestNewSQLiteEnvelopeEncryptedStoreRejectsLegacyRecords(t *testing.T) {
	ctx := context.Background()
	db, err := NewSQLiteStore(ctx, "file:legacy-envelope-factory?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Set(ctx, Credential{Ref: "legacy-credential", Value: []byte("legacy-ciphertext")}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	_, reopened, err := NewSQLiteEnvelopeEncryptedStore(ctx, "file:legacy-envelope-factory?mode=memory&cache=shared", factoryEnvelopeKeyProvider{})
	if !errors.Is(err, ErrCredentialMigrationRequired) {
		if reopened != nil {
			_ = reopened.Close()
		}
		t.Fatalf("error = %v, want ErrCredentialMigrationRequired", err)
	}
}

func TestNewSQLiteEnvelopeEncryptedStoreRequiresProvider(t *testing.T) {
	_, db, err := NewSQLiteEnvelopeEncryptedStore(context.Background(), "file:nil-provider?mode=memory&cache=shared", nil)
	if err == nil || db != nil {
		t.Fatalf("nil provider returned db=%v err=%v", db, err)
	}
}
