package credential

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"testing"
)

type migrationTestKeyring struct {
	base envelopeTestKeyring
}

func (k migrationTestKeyring) WrapDEK(ctx context.Context, ref string, dek []byte) (WrappedCredentialDEK, error) {
	nonce := make([]byte, credentialEnvelopeV1NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return WrappedCredentialDEK{}, err
	}
	base := k.base
	base.wrapNonce = nonce
	return base.WrapDEK(ctx, ref, dek)
}

func (k migrationTestKeyring) UnwrapDEK(ctx context.Context, ref, keyID string, nonce, wrapped []byte) ([]byte, error) {
	return k.base.UnwrapDEK(ctx, ref, keyID, nonce, wrapped)
}

func newMigrationTestEncryptors(t *testing.T) (*AESGCMEncryptor, *EnvelopeV1Encryptor) {
	t.Helper()
	legacy, err := NewAESGCMEncryptor([]byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatal(err)
	}
	target, err := NewEnvelopeV1Encryptor(migrationTestKeyring{base: testEnvelopeKeyring()})
	if err != nil {
		t.Fatal(err)
	}
	return legacy, target
}

func TestMigrateSQLiteCredentialsToEnvelopeV1(t *testing.T) {
	ctx := context.Background()
	db, err := NewSQLiteStore(ctx, "file:credential-migration-success?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	legacy, target := newMigrationTestEncryptors(t)
	secrets := map[string][]byte{
		"credential-a": []byte("first-secret"),
		"credential-b": []byte("second-secret"),
		"credential-c": []byte("third-secret"),
	}
	for ref, secret := range secrets {
		ciphertext, err := legacy.Encrypt(ctx, secret)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Set(ctx, Credential{Ref: ref, Value: ciphertext}); err != nil {
			t.Fatal(err)
		}
	}

	report, err := MigrateSQLiteCredentialsToEnvelopeV1(ctx, db, legacy, target, 2)
	if err != nil {
		t.Fatalf("migration failed: %v", err)
	}
	if report.Scanned != 3 || report.Migrated != 3 || report.AlreadyEnvelope != 0 {
		t.Fatalf("unexpected migration report: %+v", report)
	}

	for ref, secret := range secrets {
		raw, err := db.Get(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(raw.Value, credentialEnvelopeV1Magic) {
			t.Fatalf("credential %q was not converted to Envelope v1", ref)
		}
		plaintext, err := target.DecryptCredential(ctx, ref, raw.Value)
		if err != nil {
			t.Fatalf("decrypt migrated credential %q: %v", ref, err)
		}
		if !bytes.Equal(plaintext, secret) {
			t.Fatalf("credential %q plaintext mismatch", ref)
		}
	}
}

func TestMigrateSQLiteCredentialsToEnvelopeV1IsResumable(t *testing.T) {
	ctx := context.Background()
	db, err := NewSQLiteStore(ctx, "file:credential-migration-resume?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	legacy, target := newMigrationTestEncryptors(t)

	first, err := legacy.Encrypt(ctx, []byte("first-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Set(ctx, Credential{Ref: "a-credential", Value: first}); err != nil {
		t.Fatal(err)
	}
	if err := db.Set(ctx, Credential{Ref: "b-credential", Value: []byte("invalid-legacy-ciphertext")}); err != nil {
		t.Fatal(err)
	}

	report, err := MigrateSQLiteCredentialsToEnvelopeV1(ctx, db, legacy, target, 1)
	if err == nil {
		t.Fatal("migration unexpectedly accepted invalid legacy ciphertext")
	}
	if report.Migrated != 1 {
		t.Fatalf("first migration migrated %d records, want 1", report.Migrated)
	}

	second, err := legacy.Encrypt(ctx, []byte("second-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Set(ctx, Credential{Ref: "b-credential", Value: second}); err != nil {
		t.Fatal(err)
	}
	report, err = MigrateSQLiteCredentialsToEnvelopeV1(ctx, db, legacy, target, 1)
	if err != nil {
		t.Fatalf("resumed migration failed: %v", err)
	}
	if report.Migrated != 1 || report.AlreadyEnvelope != 1 {
		t.Fatalf("unexpected resumed migration report: %+v", report)
	}
}

func TestMigrateSQLiteCredentialsToEnvelopeV1RejectsMalformedEnvelope(t *testing.T) {
	ctx := context.Background()
	db, err := NewSQLiteStore(ctx, "file:credential-migration-malformed?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	legacy, target := newMigrationTestEncryptors(t)

	malformed := append(append([]byte(nil), credentialEnvelopeV1Magic...), []byte("not-a-valid-envelope")...)
	if err := db.Set(ctx, Credential{Ref: "malformed-envelope", Value: malformed}); err != nil {
		t.Fatal(err)
	}
	_, err = MigrateSQLiteCredentialsToEnvelopeV1(ctx, db, legacy, target, 10)
	if !errors.Is(err, ErrInvalidCredentialEnvelope) {
		t.Fatalf("error = %v, want ErrInvalidCredentialEnvelope", err)
	}
}

func TestSQLiteCredentialMigrationCompareAndSwap(t *testing.T) {
	ctx := context.Background()
	db, err := NewSQLiteStore(ctx, "file:credential-migration-cas?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Set(ctx, Credential{Ref: "credential-cas", Value: []byte("newer-ciphertext")}); err != nil {
		t.Fatal(err)
	}
	err = db.compareAndSwapValue(ctx, "credential-cas", []byte("stale-ciphertext"), []byte("replacement"))
	if !errors.Is(err, ErrCredentialMigrationConflict) {
		t.Fatalf("error = %v, want ErrCredentialMigrationConflict", err)
	}
	got, err := db.Get(ctx, "credential-cas")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Value, []byte("newer-ciphertext")) {
		t.Fatalf("CAS overwrote concurrent value: %q", got.Value)
	}
}

func TestMigrateSQLiteCredentialsToEnvelopeV1SkipsExistingEnvelope(t *testing.T) {
	ctx := context.Background()
	db, err := NewSQLiteStore(ctx, "file:credential-migration-idempotent?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	legacy, target := newMigrationTestEncryptors(t)

	envelope, err := target.EncryptCredential(ctx, "already-envelope", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Set(ctx, Credential{Ref: "already-envelope", Value: envelope}); err != nil {
		t.Fatal(err)
	}
	report, err := MigrateSQLiteCredentialsToEnvelopeV1(ctx, db, legacy, target, 10)
	if err != nil {
		t.Fatal(err)
	}
	if report.Migrated != 0 || report.AlreadyEnvelope != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}
}
