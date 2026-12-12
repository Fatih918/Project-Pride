package configuration

import (
	"context"
	"errors"
	"testing"

	"pride-ai-module/credential"
)

type rotationInvalidator struct {
	calls int
	ref   string
	err   error
}

func (i *rotationInvalidator) InvalidateConfiguration(ref string) error {
	i.calls++
	i.ref = ref
	return i.err
}

func TestCredentialRotationMovesOnlySelectedConfiguration(t *testing.T) {
	ctx := context.Background()
	credentialStore := credential.NewMemoryStore()
	credentials := credential.NewService(credentialStore)
	oldRef, err := credentials.Create(ctx, []byte("old-secret"))
	if err != nil {
		t.Fatal(err)
	}

	store := NewMemoryStore()
	first := AIConfiguration{Ref: "config-one", Name: "one", Type: "remote", ImplementationRef: "test", CredentialRef: oldRef}
	second := AIConfiguration{Ref: "config-two", Name: "two", Type: "remote", ImplementationRef: "test", CredentialRef: oldRef}
	if err := store.Create(ctx, first); err != nil { t.Fatal(err) }
	if err := store.Create(ctx, second); err != nil { t.Fatal(err) }

	invalidator := &rotationInvalidator{}
	rotation := NewCredentialRotationService(store, credentials, invalidator)
	updated, err := rotation.Rotate(ctx, first.Ref, oldRef, []byte("new-secret"))
	if err != nil { t.Fatalf("Rotate: %v", err) }
	if updated.CredentialRef == oldRef || updated.CredentialRef == "" {
		t.Fatalf("rotated credential ref = %q, old = %q", updated.CredentialRef, oldRef)
	}
	other, err := store.GetByRef(ctx, second.Ref)
	if err != nil { t.Fatal(err) }
	if other.CredentialRef != oldRef { t.Fatalf("shared configuration ref changed: got %q", other.CredentialRef) }
	oldCredential, err := credentials.Get(ctx, oldRef)
	if err != nil { t.Fatalf("old shared credential was deleted: %v", err) }
	clear(oldCredential.Value)
	newCredential, err := credentials.Get(ctx, updated.CredentialRef)
	if err != nil { t.Fatal(err) }
	if string(newCredential.Value) != "new-secret" { t.Fatal("new credential value mismatch") }
	clear(newCredential.Value)
	if invalidator.calls != 1 || invalidator.ref != first.Ref {
		t.Fatalf("invalidation = (%d, %q), want (1, %q)", invalidator.calls, invalidator.ref, first.Ref)
	}
}

func TestCredentialRotationRejectsStaleReferenceWithoutChangingConfiguration(t *testing.T) {
	ctx := context.Background()
	credentials := credential.NewService(credential.NewMemoryStore())
	oldRef, err := credentials.Create(ctx, []byte("old-secret"))
	if err != nil { t.Fatal(err) }
	store := NewMemoryStore()
	config := AIConfiguration{Ref: "config", Name: "provider", Type: "remote", ImplementationRef: "test", CredentialRef: oldRef}
	if err := store.Create(ctx, config); err != nil { t.Fatal(err) }

	rotation := NewCredentialRotationService(store, credentials, &rotationInvalidator{})
	_, err = rotation.Rotate(ctx, config.Ref, "stale-ref", []byte("new-secret"))
	if !errors.Is(err, ErrCredentialReferenceConflict) {
		t.Fatalf("Rotate error = %v, want ErrCredentialReferenceConflict", err)
	}
	current, err := store.GetByRef(ctx, config.Ref)
	if err != nil { t.Fatal(err) }
	if current.CredentialRef != oldRef { t.Fatal("configuration changed after stale rotation request") }
}

func TestCredentialRotationRetainsNewCredentialWhenInvalidationFails(t *testing.T) {
	ctx := context.Background()
	credentials := credential.NewService(credential.NewMemoryStore())
	oldRef, err := credentials.Create(ctx, []byte("old-secret"))
	if err != nil { t.Fatal(err) }
	store := NewMemoryStore()
	config := AIConfiguration{Ref: "config", Name: "provider", Type: "remote", ImplementationRef: "test", CredentialRef: oldRef}
	if err := store.Create(ctx, config); err != nil { t.Fatal(err) }

	invalidationErr := errors.New("provider close failed")
	rotation := NewCredentialRotationService(store, credentials, &rotationInvalidator{err: invalidationErr})
	updated, err := rotation.Rotate(ctx, config.Ref, oldRef, []byte("new-secret"))
	if !errors.Is(err, invalidationErr) { t.Fatalf("Rotate error = %v, want invalidation error", err) }
	if updated.CredentialRef == "" || updated.CredentialRef == oldRef { t.Fatal("rotation did not persist new credential reference") }
	if _, err := credentials.Get(ctx, updated.CredentialRef); err != nil {
		t.Fatalf("new credential must remain because configuration references it: %v", err)
	}
}
