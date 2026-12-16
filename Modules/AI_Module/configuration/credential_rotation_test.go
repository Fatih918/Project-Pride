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

type rotationProvisioner struct {
	createCalls int
	revokeCalls int
	ref         string
	secret      []byte
	createErr   error
	revokeErr   error
}

func (p *rotationProvisioner) Create(_ context.Context, secret []byte) (string, error) {
	p.createCalls++
	p.secret = append([]byte(nil), secret...)
	if p.createErr != nil {
		return p.ref, p.createErr
	}
	return p.ref, nil
}

func (p *rotationProvisioner) RevokeCredential(_ context.Context, ref string) error {
	p.revokeCalls++
	if ref != p.ref {
		return errors.New("unexpected credential reference")
	}
	return p.revokeErr
}

type failingReplaceStore struct {
	ConfigurationStore
	err error
}

func (s failingReplaceStore) ReplaceCredentialRef(context.Context, string, string, string) error {
	return s.err
}

func TestCredentialRotationMovesOnlySelectedConfiguration(t *testing.T) {
	ctx := context.Background()
	credentialStore := credential.NewMemoryStore()
	credentials := credential.NewService(credentialStore)
	oldRef, err := credentials.Create(ctx, []byte("old-secret"))
	if err != nil { t.Fatal(err) }

	store := NewMemoryStore()
	first := AIConfiguration{Ref: "config-one", Name: "one", Type: "remote", ImplementationRef: "test", CredentialRef: oldRef}
	second := AIConfiguration{Ref: "config-two", Name: "two", Type: "remote", ImplementationRef: "test", CredentialRef: oldRef}
	if err := store.Create(ctx, first); err != nil { t.Fatal(err) }
	if err := store.Create(ctx, second); err != nil { t.Fatal(err) }

	invalidator := &rotationInvalidator{}
	rotation := NewCredentialRotationService(store, credentials, invalidator)
	updated, err := rotation.Rotate(ctx, first.Ref, oldRef, []byte("new-secret"))
	if err != nil { t.Fatalf("Rotate: %v", err) }
	if updated.CredentialRef == oldRef || updated.CredentialRef == "" { t.Fatalf("rotated credential ref = %q, old = %q", updated.CredentialRef, oldRef) }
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
	if invalidator.calls != 1 || invalidator.ref != first.Ref { t.Fatalf("invalidation = (%d, %q), want (1, %q)", invalidator.calls, invalidator.ref, first.Ref) }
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
	if !errors.Is(err, ErrCredentialReferenceConflict) { t.Fatalf("Rotate error = %v, want ErrCredentialReferenceConflict", err) }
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
	if _, err := credentials.Get(ctx, updated.CredentialRef); err != nil { t.Fatalf("new credential must remain because configuration references it: %v", err) }
}

func TestHostBackedCredentialRotationUsesProvisioner(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	config := AIConfiguration{Ref: "config", Name: "provider", Type: "remote", ImplementationRef: "test", CredentialRef: "cred_old"}
	if err := store.Create(ctx, config); err != nil { t.Fatal(err) }
	provisioner := &rotationProvisioner{ref: "cred_host_new"}
	invalidator := &rotationInvalidator{}

	rotation := NewCredentialRotationServiceWithProvisioner(store, provisioner, invalidator)
	updated, err := rotation.Rotate(ctx, config.Ref, config.CredentialRef, []byte("new-secret"))
	if err != nil { t.Fatalf("Rotate: %v", err) }
	if updated.CredentialRef != provisioner.ref { t.Fatalf("credential ref = %q, want Host ref %q", updated.CredentialRef, provisioner.ref) }
	if provisioner.createCalls != 1 || provisioner.revokeCalls != 0 { t.Fatalf("provisioner calls = create %d, revoke %d", provisioner.createCalls, provisioner.revokeCalls) }
	if string(provisioner.secret) != "new-secret" { t.Fatal("provisioner did not receive rotation secret") }
	if invalidator.calls != 1 { t.Fatalf("invalidation calls = %d, want 1", invalidator.calls) }
}

func TestHostBackedCredentialRotationRevokesNewCredentialWhenReferenceSwapFails(t *testing.T) {
	ctx := context.Background()
	casErr := errors.New("compare-and-swap failed")
	base := NewMemoryStore()
	config := AIConfiguration{Ref: "config", Name: "provider", Type: "remote", ImplementationRef: "test", CredentialRef: "cred_old"}
	if err := base.Create(ctx, config); err != nil { t.Fatal(err) }
	provisioner := &rotationProvisioner{ref: "cred_host_new"}
	rotation := NewCredentialRotationServiceWithProvisioner(failingReplaceStore{ConfigurationStore: base, err: casErr}, provisioner, &rotationInvalidator{})

	_, err := rotation.Rotate(ctx, config.Ref, config.CredentialRef, []byte("new-secret"))
	if !errors.Is(err, casErr) { t.Fatalf("Rotate error = %v, want CAS error", err) }
	if provisioner.createCalls != 1 || provisioner.revokeCalls != 1 { t.Fatalf("provisioner calls = create %d, revoke %d; want 1 each", provisioner.createCalls, provisioner.revokeCalls) }
	current, err := base.GetByRef(ctx, config.Ref)
	if err != nil { t.Fatal(err) }
	if current.CredentialRef != config.CredentialRef { t.Fatal("configuration changed after failed reference swap") }
}

func TestHostBackedCredentialRotationReturnsCleanupFailure(t *testing.T) {
	ctx := context.Background()
	casErr := errors.New("compare-and-swap failed")
	revokeErr := errors.New("Host revoke unavailable")
	base := NewMemoryStore()
	config := AIConfiguration{Ref: "config", Name: "provider", Type: "remote", ImplementationRef: "test", CredentialRef: "cred_old"}
	if err := base.Create(ctx, config); err != nil { t.Fatal(err) }
	provisioner := &rotationProvisioner{ref: "cred_host_new", revokeErr: revokeErr}
	rotation := NewCredentialRotationServiceWithProvisioner(failingReplaceStore{ConfigurationStore: base, err: casErr}, provisioner, &rotationInvalidator{})

	_, err := rotation.Rotate(ctx, config.Ref, config.CredentialRef, []byte("new-secret"))
	if !errors.Is(err, casErr) || !errors.Is(err, revokeErr) { t.Fatalf("Rotate error = %v, want CAS and revoke errors", err) }
	if provisioner.revokeCalls != 1 { t.Fatalf("revoke calls = %d, want 1", provisioner.revokeCalls) }
}

func TestHostBackedCredentialRotationRevokesReferenceReturnedWithProvisioningError(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	config := AIConfiguration{Ref: "config", Name: "provider", Type: "remote", ImplementationRef: "test", CredentialRef: "cred_old"}
	if err := store.Create(ctx, config); err != nil {
		t.Fatal(err)
	}
	provisionErr := errors.New("activation outcome uncertain")
	provisioner := &rotationProvisioner{ref: "cred_host_partial", createErr: provisionErr}
	rotation := NewCredentialRotationServiceWithProvisioner(store, provisioner, &rotationInvalidator{})

	_, err := rotation.Rotate(ctx, config.Ref, config.CredentialRef, []byte("new-secret"))
	if !errors.Is(err, provisionErr) {
		t.Fatalf("Rotate error = %v, want provisioning error", err)
	}
	if provisioner.revokeCalls != 1 {
		t.Fatalf("revoke calls = %d, want 1", provisioner.revokeCalls)
	}
	current, err := store.GetByRef(ctx, config.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if current.CredentialRef != config.CredentialRef {
		t.Fatal("configuration changed after provisioning error")
	}
}
