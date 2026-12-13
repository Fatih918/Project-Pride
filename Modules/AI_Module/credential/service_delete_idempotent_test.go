package credential

import (
	"context"
	"errors"
	"testing"
)

type deleteErrorStore struct {
	Store
	deleteErr error
	calls     int
}

func (s *deleteErrorStore) Delete(context.Context, string) error {
	s.calls++
	return s.deleteErr
}

func TestDeleteIdempotentDeletesExistingCredentialAndAcceptsMissingRetry(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	service := NewService(store)

	ref, err := service.Create(ctx, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteIdempotent(ctx, ref); err != nil {
		t.Fatalf("first DeleteIdempotent() failed: %v", err)
	}
	if err := service.DeleteIdempotent(ctx, ref); err != nil {
		t.Fatalf("retry DeleteIdempotent() failed: %v", err)
	}
	if _, err := store.Get(ctx, ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("credential still exists or returned unexpected error: %v", err)
	}
}

func TestDeleteIdempotentPreservesReferenceInUseError(t *testing.T) {
	store := &deleteErrorStore{deleteErr: ErrInUse}
	service := NewService(store)

	err := service.DeleteIdempotent(context.Background(), "cred_shared")
	if !errors.Is(err, ErrInUse) {
		t.Fatalf("DeleteIdempotent() error = %v, want ErrInUse", err)
	}
	if store.calls != 1 {
		t.Fatalf("Delete calls = %d, want 1", store.calls)
	}
}

func TestDeleteIdempotentPreservesStorageErrors(t *testing.T) {
	storageErr := errors.New("storage unavailable")
	store := &deleteErrorStore{deleteErr: storageErr}
	service := NewService(store)

	err := service.DeleteIdempotent(context.Background(), "cred_retry")
	if !errors.Is(err, storageErr) {
		t.Fatalf("DeleteIdempotent() error = %v, want wrapped storage error", err)
	}
}

func TestDeleteIdempotentRejectsInvalidInputs(t *testing.T) {
	if err := (*Service)(nil).DeleteIdempotent(context.Background(), "cred_test"); err == nil {
		t.Fatal("nil service unexpectedly accepted")
	}
	if err := NewService(nil).DeleteIdempotent(context.Background(), "cred_test"); err == nil {
		t.Fatal("nil store unexpectedly accepted")
	}
	if err := NewService(NewMemoryStore()).DeleteIdempotent(context.Background(), ""); err == nil {
		t.Fatal("empty reference unexpectedly accepted")
	}
}

func TestDeleteIdempotentHonorsCanceledContext(t *testing.T) {
	store := &deleteErrorStore{deleteErr: ErrNotFound}
	service := NewService(store)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := service.DeleteIdempotent(ctx, "cred_test"); !errors.Is(err, context.Canceled) {
		t.Fatalf("DeleteIdempotent() error = %v, want context.Canceled", err)
	}
	if store.calls != 0 {
		t.Fatalf("Delete calls = %d, want 0 for canceled context", store.calls)
	}
}
