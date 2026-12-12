package selection

import (
	"context"
	"path/filepath"
	"testing"

	"pride-ai-module/configuration"
	"pride-ai-module/credential"
	selectioncontract "pride-ai-module/contracts/selection"
)

func TestConfigurationStoreAdapterPersistsSelectionAcrossRestart(t *testing.T) {
	ctx := context.Background()
	dsn := "file:" + filepath.Join(t.TempDir(), "ai-module.db")

	store, err := configuration.NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("NewSQLiteStore returned error: %v", err)
	}

	credentials, err := credential.NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("NewSQLiteStore for credentials returned error: %v", err)
	}
	defer func() {
		if err := credentials.Close(); err != nil {
			t.Errorf("credential store Close returned error: %v", err)
		}
	}()
	if err := credentials.Set(ctx, credential.Credential{
		Ref:   "credential-gemini",
		Value: []byte("test-ciphertext"),
	}); err != nil {
		t.Fatalf("seed credential: %v", err)
	}

	const configurationRef = "config-gemini"
	if err := store.Create(ctx, configuration.AIConfiguration{
		Ref:               configurationRef,
		Name:              "Gemini",
		Type:              "remote",
		ImplementationRef: "gemini",
		ConnectionParameters: map[string]any{
			"model": "test-model",
		},
		CredentialRef: "credential-gemini",
	}); err != nil {
		t.Fatalf("Create returned error: %v", err)
	}

	service := NewService(NewConfigurationStoreAdapter(store))
	if err := service.Select(ctx, configurationRef); err != nil {
		t.Fatalf("Select returned error: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close returned error: %v", err)
	}

	reopened, err := configuration.NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("reopen NewSQLiteStore returned error: %v", err)
	}
	defer func() {
		if err := reopened.Close(); err != nil {
			t.Errorf("reopened store Close returned error: %v", err)
		}
	}()

	restartedService := NewService(NewConfigurationStoreAdapter(reopened))
	selected, err := restartedService.GetSelected(ctx)
	if err != nil {
		t.Fatalf("GetSelected after restart returned error: %v", err)
	}
	if selected.ConfigurationRef != configurationRef {
		t.Fatalf("selected configuration = %q, want %q", selected.ConfigurationRef, configurationRef)
	}
}

func TestConfigurationStoreAdapterRejectsEmptySelection(t *testing.T) {
	store := configuration.NewMemoryStore()
	adapter := NewConfigurationStoreAdapter(store)

	err := adapter.Set(context.Background(), selectioncontract.ConfigurationSelection{})
	if err != ErrConfigurationRefEmpty {
		t.Fatalf("Set error = %v, want %v", err, ErrConfigurationRefEmpty)
	}
}
