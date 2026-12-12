package configuration

import (
	"context"
	"errors"
	"testing"

	"pride-ai-module/credential"
)

func TestSQLiteReplaceCredentialRefUsesCompareAndSwap(t *testing.T) {
	ctx := context.Background()
	configurations, credentials := openSharedCredentialConfigurationStores(t)

	for _, ref := range []string{"cred_old", "cred_new"} {
		if err := credentials.Set(ctx, credential.Credential{Ref: ref, Value: []byte("ciphertext")}); err != nil {
			t.Fatalf("seed %s: %v", ref, err)
		}
	}
	config := AIConfiguration{
		Ref: "config_rotation",
		Name: "rotation",
		Type: "remote",
		ImplementationRef: "test.provider",
		CredentialRef: "cred_old",
	}
	if err := configurations.Create(ctx, config); err != nil {
		t.Fatalf("create configuration: %v", err)
	}

	if err := configurations.ReplaceCredentialRef(ctx, config.Ref, "stale_old", "cred_new"); !errors.Is(err, ErrCredentialReferenceConflict) {
		t.Fatalf("stale replacement error = %v, want conflict", err)
	}
	if err := configurations.ReplaceCredentialRef(ctx, config.Ref, "cred_old", "missing_new"); !errors.Is(err, credential.ErrNotFound) {
		t.Fatalf("missing new credential error = %v, want credential.ErrNotFound", err)
	}
	if err := configurations.ReplaceCredentialRef(ctx, config.Ref, "cred_old", "cred_new"); err != nil {
		t.Fatalf("replace credential reference: %v", err)
	}

	stored, err := configurations.GetByRef(ctx, config.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if stored.CredentialRef != "cred_new" {
		t.Fatalf("stored credential ref = %q, want cred_new", stored.CredentialRef)
	}
}
