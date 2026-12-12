package main

import (
	"context"
	"errors"
	"testing"

	"pride-ai-module/configuration"
	"pride-ai-module/credential"
)

type failingDeleteConfigurationStore struct {
	configuration.ConfigurationStore
	deleteErr error
}

func (s failingDeleteConfigurationStore) Delete(ctx context.Context, ref string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	return s.ConfigurationStore.Delete(ctx, ref)
}

func TestRollbackInitialConfigurationDeletesConfigurationAndCredential(t *testing.T) {
	ctx := context.Background()
	configurations := configuration.NewMemoryStore()
	credentialStore := credential.NewMemoryStore()
	credentials := credential.NewService(credentialStore)

	credentialRef, err := credentials.Create(ctx, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	created := configuration.AIConfiguration{
		Ref:               "config-created",
		Name:              "bootstrap",
		Type:              "remote",
		ImplementationRef: "test.provider",
		CredentialRef:     credentialRef,
	}
	if err := configurations.Create(ctx, created); err != nil {
		t.Fatal(err)
	}

	selectionErr := errors.New("selection failed")
	err = rollbackInitialConfiguration(configurations, credentials, created, selectionErr)
	if !errors.Is(err, selectionErr) {
		t.Fatalf("rollback error = %v, want selection error", err)
	}
	if _, err := configurations.GetByRef(ctx, created.Ref); !errors.Is(err, configuration.ErrConfigurationRefNotFound) {
		t.Fatalf("configuration still exists or unexpected error: %v", err)
	}
	if _, err := credentials.Get(ctx, credentialRef); !errors.Is(err, credential.ErrNotFound) {
		t.Fatalf("credential still exists or unexpected error: %v", err)
	}
}

func TestRollbackInitialConfigurationRetainsCredentialWhenConfigurationDeleteFails(t *testing.T) {
	ctx := context.Background()
	base := configuration.NewMemoryStore()
	credentialStore := credential.NewMemoryStore()
	credentials := credential.NewService(credentialStore)

	credentialRef, err := credentials.Create(ctx, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	created := configuration.AIConfiguration{
		Ref:               "config-retained",
		Name:              "bootstrap",
		Type:              "remote",
		ImplementationRef: "test.provider",
		CredentialRef:     credentialRef,
	}
	if err := base.Create(ctx, created); err != nil {
		t.Fatal(err)
	}

	deleteErr := errors.New("configuration delete failed")
	selectionErr := errors.New("selection failed")
	store := failingDeleteConfigurationStore{ConfigurationStore: base, deleteErr: deleteErr}
	err = rollbackInitialConfiguration(store, credentials, created, selectionErr)
	if !errors.Is(err, selectionErr) || !errors.Is(err, deleteErr) {
		t.Fatalf("rollback error = %v, want selection and delete errors", err)
	}
	if _, err := base.GetByRef(ctx, created.Ref); err != nil {
		t.Fatalf("configuration should remain when delete failed: %v", err)
	}
	if _, err := credentials.Get(ctx, credentialRef); err != nil {
		t.Fatalf("credential must remain while configuration still references it: %v", err)
	}
}

func TestRollbackInitialConfigurationReportsCredentialDeleteFailure(t *testing.T) {
	ctx := context.Background()
	configurations := configuration.NewMemoryStore()
	credentialStore := &failingDeleteCredentialStore{
		MemoryStore: credential.NewMemoryStore(),
		deleteErr: errors.New("credential delete failed"),
	}
	credentials := credential.NewService(credentialStore)
	credentialRef, err := credentials.Create(ctx, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	created := configuration.AIConfiguration{
		Ref:               "config-credential-delete-failure",
		Name:              "bootstrap",
		Type:              "remote",
		ImplementationRef: "test.provider",
		CredentialRef:     credentialRef,
	}
	if err := configurations.Create(ctx, created); err != nil {
		t.Fatal(err)
	}

	selectionErr := errors.New("selection failed")
	err = rollbackInitialConfiguration(configurations, credentials, created, selectionErr)
	if !errors.Is(err, selectionErr) || !errors.Is(err, credentialStore.deleteErr) {
		t.Fatalf("rollback error = %v, want selection and credential delete errors", err)
	}
	if _, err := configurations.GetByRef(ctx, created.Ref); !errors.Is(err, configuration.ErrConfigurationRefNotFound) {
		t.Fatalf("configuration should be removed: %v", err)
	}
}

type failingDeleteCredentialStore struct {
	*credential.MemoryStore
	deleteErr error
}

func (s *failingDeleteCredentialStore) Delete(ctx context.Context, ref string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	return s.MemoryStore.Delete(ctx, ref)
}
