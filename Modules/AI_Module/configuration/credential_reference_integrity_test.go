package configuration

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"pride-ai-module/credential"
)

func openSharedCredentialConfigurationStores(t *testing.T) (*SQLiteStore, *credential.SQLiteStore) {
	t.Helper()

	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "ai-module.db")

	configurations, err := NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("open configuration store: %v", err)
	}
	t.Cleanup(func() {
		if err := configurations.Close(); err != nil {
			t.Errorf("close configuration store: %v", err)
		}
	})

	credentials, err := credential.NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("open credential store: %v", err)
	}
	t.Cleanup(func() {
		if err := credentials.Close(); err != nil {
			t.Errorf("close credential store: %v", err)
		}
	})

	return configurations, credentials
}

func TestSQLiteCredentialDeleteRejectedWhileReferenced(t *testing.T) {
	ctx := context.Background()
	configurations, credentials := openSharedCredentialConfigurationStores(t)

	const credentialRef = "cred_shared_reference"
	if err := credentials.Set(ctx, credential.Credential{
		Ref:   credentialRef,
		Value: []byte("ciphertext"),
	}); err != nil {
		t.Fatalf("store credential: %v", err)
	}

	for _, ref := range []string{"config_one", "config_two"} {
		if err := configurations.Create(ctx, AIConfiguration{
			Ref:               ref,
			Name:              ref,
			Type:              "remote",
			ImplementationRef: "test.provider",
			CredentialRef:     credentialRef,
		}); err != nil {
			t.Fatalf("create %s with shared credential: %v", ref, err)
		}
	}

	if err := credentials.Delete(ctx, credentialRef); !errors.Is(err, credential.ErrInUse) {
		t.Fatalf("Delete() error = %v, want credential.ErrInUse", err)
	}

	if err := configurations.Delete(ctx, "config_one"); err != nil {
		t.Fatalf("delete first configuration: %v", err)
	}
	if err := credentials.Delete(ctx, credentialRef); !errors.Is(err, credential.ErrInUse) {
		t.Fatalf("Delete() after first configuration removal = %v, want credential.ErrInUse", err)
	}

	if err := configurations.Delete(ctx, "config_two"); err != nil {
		t.Fatalf("delete second configuration: %v", err)
	}
	if err := credentials.Delete(ctx, credentialRef); err != nil {
		t.Fatalf("Delete() after final reference removal: %v", err)
	}
}

func TestSQLiteConfigurationCreateRejectsMissingCredential(t *testing.T) {
	ctx := context.Background()
	configurations, _ := openSharedCredentialConfigurationStores(t)

	err := configurations.Create(ctx, AIConfiguration{
		Ref:               "config_missing_credential",
		Name:              "missing credential",
		Type:              "remote",
		ImplementationRef: "test.provider",
		CredentialRef:     "cred_does_not_exist",
	})
	if !errors.Is(err, credential.ErrNotFound) {
		t.Fatalf("Create() error = %v, want credential.ErrNotFound", err)
	}
}

func TestSQLiteCredentialDeleteAndConfigurationCreateAreAtomic(t *testing.T) {
	ctx := context.Background()
	configurations, credentials := openSharedCredentialConfigurationStores(t)

	for i := 0; i < 25; i++ {
		credentialRef := "cred_race_" + strconv.Itoa(i)
		configurationRef := "config_race_" + strconv.Itoa(i)
		if err := credentials.Set(ctx, credential.Credential{
			Ref:   credentialRef,
			Value: []byte("ciphertext"),
		}); err != nil {
			t.Fatalf("seed credential %d: %v", i, err)
		}

		start := make(chan struct{})
		var wait sync.WaitGroup
		wait.Add(2)

		var createErr, deleteErr error
		go func() {
			defer wait.Done()
			<-start
			createErr = configurations.Create(ctx, AIConfiguration{
				Ref:               configurationRef,
				Name:              configurationRef,
				Type:              "remote",
				ImplementationRef: "test.provider",
				CredentialRef:     credentialRef,
			})
		}()
		go func() {
			defer wait.Done()
			<-start
			deleteErr = credentials.Delete(ctx, credentialRef)
		}()

		close(start)
		wait.Wait()

		switch {
		case createErr == nil && errors.Is(deleteErr, credential.ErrInUse):
			// Configuration creation won; deletion observed the committed reference.
		case errors.Is(createErr, credential.ErrNotFound) && deleteErr == nil:
			// Credential deletion won; configuration creation observed no credential.
		default:
			t.Fatalf(
				"race %d violated reference integrity: create error = %v, delete error = %v",
				i,
				createErr,
				deleteErr,
			)
		}
	}
}
