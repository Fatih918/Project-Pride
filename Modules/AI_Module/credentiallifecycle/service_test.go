package credentiallifecycle

import (
	"context"
	"errors"
	"testing"

	"pride-ai-module/credential"
)

type inUseCredentialStore struct{ credential.Store }
func (inUseCredentialStore) Delete(context.Context, string) error { return credential.ErrInUse }

func TestPayloadServiceDeleteIsIdempotent(t *testing.T) {
	store := credential.NewMemoryStore()
	credentials := credential.NewService(store)
	ref, err := credentials.Create(context.Background(), []byte("secret"))
	if err != nil { t.Fatal(err) }
	service, err := NewPayloadService(credentials)
	if err != nil { t.Fatal(err) }
	for i := 0; i < 2; i++ {
		if err := service.DeleteCredential(context.Background(), ref); err != nil {
			t.Fatalf("delete attempt %d: %v", i+1, err)
		}
	}
	if _, err := store.Get(context.Background(), ref); !errors.Is(err, credential.ErrNotFound) {
		t.Fatalf("credential remains or unexpected error: %v", err)
	}
}

func TestPayloadServicePreservesInUse(t *testing.T) {
	service, err := NewPayloadService(credential.NewService(inUseCredentialStore{}))
	if err != nil { t.Fatal(err) }
	if err := service.DeleteCredential(context.Background(), "cred_shared"); !errors.Is(err, credential.ErrInUse) {
		t.Fatalf("error = %v, want credential.ErrInUse", err)
	}
}

func TestPayloadServiceRejectsInvalidInputsAndDependencies(t *testing.T) {
	if _, err := NewPayloadService(nil); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("NewPayloadService(nil) error = %v", err)
	}
	if err := (*PayloadService)(nil).DeleteCredential(context.Background(), "cred_test"); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("nil receiver error = %v", err)
	}
	service, _ := NewPayloadService(credential.NewService(credential.NewMemoryStore()))
	if err := service.DeleteCredential(context.Background(), ""); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty reference error = %v", err)
	}
	if err := service.DeleteCredential(nil, "cred_test"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("nil context error = %v", err)
	}
}

func TestPayloadServiceHonorsCanceledContext(t *testing.T) {
	service, _ := NewPayloadService(credential.NewService(credential.NewMemoryStore()))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := service.DeleteCredential(ctx, "cred_test"); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}
