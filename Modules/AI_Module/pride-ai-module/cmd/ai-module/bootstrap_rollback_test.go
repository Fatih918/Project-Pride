package main

import (
	"context"
	"errors"
	"testing"

	"pride-ai-module/configuration"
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

func TestRollbackInitialConfigurationDeletesConfigurationAndRevokesCredential(t *testing.T) {
	ctx := context.Background()
	configurations := configuration.NewMemoryStore()
	created := configuration.AIConfiguration{
		Ref: "config-created", Name: "bootstrap", Type: "remote",
		ImplementationRef: "test.provider", CredentialRef: "cred_host_issued",
	}
	if err := configurations.Create(ctx, created); err != nil {
		t.Fatal(err)
	}

	selectionErr := errors.New("selection failed")
	var revokedRef string
	cleanup := func(_ context.Context, ref string) error {
		revokedRef = ref
		return nil
	}
	err := rollbackInitialConfiguration(configurations, created, selectionErr, cleanup)
	if !errors.Is(err, selectionErr) {
		t.Fatalf("rollback error = %v, want selection error", err)
	}
	if revokedRef != created.CredentialRef {
		t.Fatalf("revoked credential ref = %q, want %q", revokedRef, created.CredentialRef)
	}
	if _, err := configurations.GetByRef(ctx, created.Ref); !errors.Is(err, configuration.ErrConfigurationRefNotFound) {
		t.Fatalf("configuration still exists or unexpected error: %v", err)
	}
}

func TestRollbackInitialConfigurationRetainsCredentialWhenConfigurationDeleteFails(t *testing.T) {
	ctx := context.Background()
	base := configuration.NewMemoryStore()
	created := configuration.AIConfiguration{
		Ref: "config-retained", Name: "bootstrap", Type: "remote",
		ImplementationRef: "test.provider", CredentialRef: "cred_host_issued",
	}
	if err := base.Create(ctx, created); err != nil {
		t.Fatal(err)
	}

	deleteErr := errors.New("configuration delete failed")
	selectionErr := errors.New("selection failed")
	store := failingDeleteConfigurationStore{ConfigurationStore: base, deleteErr: deleteErr}
	cleanupCalls := 0
	cleanup := func(context.Context, string) error {
		cleanupCalls++
		return nil
	}
	err := rollbackInitialConfiguration(store, created, selectionErr, cleanup)
	if !errors.Is(err, selectionErr) || !errors.Is(err, deleteErr) {
		t.Fatalf("rollback error = %v, want selection and delete errors", err)
	}
	if cleanupCalls != 0 {
		t.Fatalf("credential cleanup called %d times after configuration delete failed", cleanupCalls)
	}
	if _, err := base.GetByRef(ctx, created.Ref); err != nil {
		t.Fatalf("configuration should remain when delete failed: %v", err)
	}
}

func TestRollbackInitialConfigurationReportsHostRevocationFailure(t *testing.T) {
	configurations := configuration.NewMemoryStore()
	created := configuration.AIConfiguration{
		Ref: "config-revoke-failure", Name: "bootstrap", Type: "remote",
		ImplementationRef: "test.provider", CredentialRef: "cred_host_issued",
	}
	if err := configurations.Create(context.Background(), created); err != nil {
		t.Fatal(err)
	}
	selectionErr := errors.New("selection failed")
	revokeErr := errors.New("Host unavailable during revoke")
	cleanup := func(context.Context, string) error { return revokeErr }

	err := rollbackInitialConfiguration(configurations, created, selectionErr, cleanup)
	if !errors.Is(err, selectionErr) || !errors.Is(err, revokeErr) {
		t.Fatalf("rollback error = %v, want selection and Host revocation errors", err)
	}
	if _, err := configurations.GetByRef(context.Background(), created.Ref); !errors.Is(err, configuration.ErrConfigurationRefNotFound) {
		t.Fatalf("configuration should be removed before revocation attempt: %v", err)
	}
}

func TestRollbackInitialConfigurationFailsClosedWithoutCredentialCleanup(t *testing.T) {
	configurations := configuration.NewMemoryStore()
	created := configuration.AIConfiguration{
		Ref: "config-no-cleanup", Name: "bootstrap", Type: "remote",
		ImplementationRef: "test.provider", CredentialRef: "cred_host_issued",
	}
	if err := configurations.Create(context.Background(), created); err != nil {
		t.Fatal(err)
	}
	selectionErr := errors.New("selection failed")
	err := rollbackInitialConfiguration(configurations, created, selectionErr, nil)
	if !errors.Is(err, selectionErr) || err == selectionErr {
		t.Fatalf("rollback error = %v, want selection and cleanup-unavailable errors", err)
	}
}
