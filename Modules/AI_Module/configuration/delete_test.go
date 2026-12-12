package configuration

import (
	"context"
	"errors"
	"testing"
)

type deleteTestInvalidator struct {
	calls int
	ref   string
	err   error
}

func (i *deleteTestInvalidator) InvalidateConfiguration(ref string) error {
	i.calls++
	i.ref = ref
	return i.err
}

func createDeleteTestConfiguration(t *testing.T, store *MemoryStore, ref string) {
	t.Helper()
	if err := store.Create(context.Background(), AIConfiguration{
		Ref: ref, Name: ref, Type: "remote", ImplementationRef: "test.provider",
	}); err != nil {
		t.Fatalf("create configuration: %v", err)
	}
}

func TestConfigurationServiceDeleteInvalidatesBeforeRemovingConfiguration(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	createDeleteTestConfiguration(t, store, "config-delete")
	invalidator := &deleteTestInvalidator{}
	service := NewConfigurationService(store, nil)

	if err := service.Delete(ctx, "config-delete", invalidator); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if invalidator.calls != 1 || invalidator.ref != "config-delete" {
		t.Fatalf("invalidation = (%d, %q), want (1, config-delete)", invalidator.calls, invalidator.ref)
	}
	if _, err := store.GetByRef(ctx, "config-delete"); !errors.Is(err, ErrConfigurationRefNotFound) {
		t.Fatalf("configuration remains after delete: %v", err)
	}
}

func TestConfigurationServiceDeleteAbortsWhenInvalidationFails(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	createDeleteTestConfiguration(t, store, "config-retained")
	invalidationErr := errors.New("provider cache close failed")
	invalidator := &deleteTestInvalidator{err: invalidationErr}
	service := NewConfigurationService(store, nil)

	err := service.Delete(ctx, "config-retained", invalidator)
	if !errors.Is(err, invalidationErr) {
		t.Fatalf("Delete error = %v, want invalidation error", err)
	}
	if _, err := store.GetByRef(ctx, "config-retained"); err != nil {
		t.Fatalf("configuration must remain when invalidation fails: %v", err)
	}
}

func TestConfigurationServiceDeleteRequiresInvalidator(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	createDeleteTestConfiguration(t, store, "config-no-invalidator")
	service := NewConfigurationService(store, nil)

	if err := service.Delete(ctx, "config-no-invalidator", nil); err == nil {
		t.Fatal("Delete must fail closed without a cache invalidator")
	}
	if _, err := store.GetByRef(ctx, "config-no-invalidator"); err != nil {
		t.Fatalf("configuration must remain without invalidation: %v", err)
	}
}

func TestConfigurationServiceDeleteMissingConfigurationDoesNotInvalidate(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	invalidator := &deleteTestInvalidator{}
	service := NewConfigurationService(store, nil)

	err := service.Delete(ctx, "missing", invalidator)
	if !errors.Is(err, ErrConfigurationRefNotFound) {
		t.Fatalf("Delete error = %v, want not found", err)
	}
	if invalidator.calls != 0 {
		t.Fatalf("invalidator called %d times for missing configuration", invalidator.calls)
	}
}
