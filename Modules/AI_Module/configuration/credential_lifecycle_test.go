package configuration

import (
	"context"
	"errors"
	"testing"

	"pride-ai-module/credential"
)

type lifecycleCredentialStore struct {
	values     map[string]credential.Credential
	deleteErr  error
	deleteCall int
	lastRef    string
}

func newLifecycleCredentialStore() *lifecycleCredentialStore {
	return &lifecycleCredentialStore{
		values: make(map[string]credential.Credential),
	}
}

func (s *lifecycleCredentialStore) Get(ctx context.Context, ref string) (credential.Credential, error) {
	if err := ctx.Err(); err != nil {
		return credential.Credential{}, err
	}
	value, ok := s.values[ref]
	if !ok {
		return credential.Credential{}, credential.ErrNotFound
	}
	return credential.Credential{Ref: value.Ref, Value: append([]byte(nil), value.Value...)}, nil
}

func (s *lifecycleCredentialStore) Set(ctx context.Context, value credential.Credential) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.values[value.Ref] = credential.Credential{Ref: value.Ref, Value: append([]byte(nil), value.Value...)}
	return nil
}

func (s *lifecycleCredentialStore) Delete(ctx context.Context, ref string) error {
	s.deleteCall++
	s.lastRef = ref
	if s.deleteErr != nil {
		return s.deleteErr
	}
	if _, ok := s.values[ref]; !ok {
		return credential.ErrNotFound
	}
	delete(s.values, ref)
	return nil
}

type lifecycleConfigurationStore struct {
	*MemoryStore
	createErr   error
	createCalls int
}

func (s *lifecycleConfigurationStore) Create(ctx context.Context, value AIConfiguration) error {
	s.createCalls++
	if s.createErr != nil {
		return s.createErr
	}
	return s.MemoryStore.Create(ctx, value)
}

func TestConfigurationCreateRejectsMissingCredentialReference(t *testing.T) {
	ctx := context.Background()
	credentials := credential.NewService(credential.NewMemoryStore())
	store := &lifecycleConfigurationStore{MemoryStore: NewMemoryStore()}
	service := NewConfigurationService(store, credentials)

	_, err := service.Create(ctx, CreateConfigurationRequest{
		Name: "missing-credential",
		Type: "remote",
		ImplementationRef: "test.provider",
		CredentialRef: "cred_missing",
	})
	if !errors.Is(err, credential.ErrNotFound) {
		t.Fatalf("Create() error = %v, want credential.ErrNotFound", err)
	}
	if store.createCalls != 0 {
		t.Fatalf("configuration store Create() called %d times, want 0", store.createCalls)
	}
}

func TestConfigurationCreateRollsBackNewCredentialWhenPersistenceFails(t *testing.T) {
	ctx := context.Background()
	credentialsStore := newLifecycleCredentialStore()
	credentials := credential.NewService(credentialsStore)
	persistenceErr := errors.New("configuration persistence failed")
	store := &lifecycleConfigurationStore{
		MemoryStore: NewMemoryStore(),
		createErr: persistenceErr,
	}
	service := NewConfigurationService(store, credentials)

	_, err := service.Create(ctx, CreateConfigurationRequest{
		Name: "rollback-credential",
		Type: "remote",
		ImplementationRef: "test.provider",
		Secret: []byte("test-secret"),
	})
	if !errors.Is(err, persistenceErr) {
		t.Fatalf("Create() error = %v, want persistence error", err)
	}
	if credentialsStore.deleteCall != 1 {
		t.Fatalf("credential Delete() called %d times, want 1", credentialsStore.deleteCall)
	}
	if _, exists := credentialsStore.values[credentialsStore.lastRef]; exists {
		t.Fatal("credential remained stored after configuration persistence failed")
	}
}

func TestConfigurationCreateReportsCredentialRollbackFailure(t *testing.T) {
	ctx := context.Background()
	credentialsStore := newLifecycleCredentialStore()
	cleanupErr := errors.New("credential cleanup failed")
	credentialsStore.deleteErr = cleanupErr
	credentials := credential.NewService(credentialsStore)
	persistenceErr := errors.New("configuration persistence failed")
	store := &lifecycleConfigurationStore{
		MemoryStore: NewMemoryStore(),
		createErr: persistenceErr,
	}
	service := NewConfigurationService(store, credentials)

	_, err := service.Create(ctx, CreateConfigurationRequest{
		Name: "rollback-error",
		Type: "remote",
		ImplementationRef: "test.provider",
		Secret: []byte("test-secret"),
	})
	if !errors.Is(err, persistenceErr) {
		t.Fatalf("Create() error = %v, want persistence error", err)
	}
	if !errors.Is(err, cleanupErr) {
		t.Fatalf("Create() error = %v, want rollback error", err)
	}
}


type configurationProvisionerStub struct {
	ref string
	createErr error
	revokeErr error
	createCalls int
	revokeCalls int
	revokedRef string
}

func (p *configurationProvisionerStub) Create(_ context.Context, _ []byte) (string, error) {
	p.createCalls++
	return p.ref, p.createErr
}
func (p *configurationProvisionerStub) RevokeCredential(_ context.Context, ref string) error {
	p.revokeCalls++
	p.revokedRef = ref
	return p.revokeErr
}

func TestConfigurationCreateUsesHostProvisionerAndRevokesOnPersistenceFailure(t *testing.T) {
	ctx := context.Background()
	persistenceErr := errors.New("configuration persistence failed")
	store := &lifecycleConfigurationStore{MemoryStore: NewMemoryStore(), createErr: persistenceErr}
	provisioner := &configurationProvisionerStub{ref: "cred_host_issued"}
	service := NewConfigurationServiceWithProvisioner(store, nil, provisioner)

	_, err := service.Create(ctx, CreateConfigurationRequest{
		Name: "host-provisioned", Type: "remote", ImplementationRef: "test.provider",
		Secret: []byte("secret"),
	})
	if !errors.Is(err, persistenceErr) { t.Fatalf("Create error = %v, want persistence error", err) }
	if provisioner.createCalls != 1 { t.Fatalf("Host provisioning calls = %d, want 1", provisioner.createCalls) }
	if provisioner.revokeCalls != 1 || provisioner.revokedRef != "cred_host_issued" {
		t.Fatalf("Host revoke calls/ref = %d/%q", provisioner.revokeCalls, provisioner.revokedRef)
	}
}

func TestConfigurationCreateRevokesPartialProvisioningFailure(t *testing.T) {
	ctx := context.Background()
	provisionErr := errors.New("activation outcome uncertain")
	provisioner := &configurationProvisionerStub{ref: "cred_host_partial", createErr: provisionErr}
	service := NewConfigurationServiceWithProvisioner(NewMemoryStore(), nil, provisioner)

	_, err := service.Create(ctx, CreateConfigurationRequest{
		Name: "partial", Type: "remote", ImplementationRef: "test.provider", Secret: []byte("secret"),
	})
	if !errors.Is(err, provisionErr) { t.Fatalf("Create error = %v, want provisioning error", err) }
	if provisioner.revokeCalls != 1 || provisioner.revokedRef != "cred_host_partial" {
		t.Fatalf("partial Host credential was not revoked: calls/ref=%d/%q", provisioner.revokeCalls, provisioner.revokedRef)
	}
}

func TestConfigurationCreateReportsHostRevocationFailure(t *testing.T) {
	ctx := context.Background()
	persistenceErr := errors.New("configuration persistence failed")
	revokeErr := errors.New("Host unavailable during revoke")
	provisioner := &configurationProvisionerStub{ref: "cred_host_issued", revokeErr: revokeErr}
	store := &lifecycleConfigurationStore{MemoryStore: NewMemoryStore(), createErr: persistenceErr}
	service := NewConfigurationServiceWithProvisioner(store, nil, provisioner)

	_, err := service.Create(ctx, CreateConfigurationRequest{
		Name: "revoke-failure", Type: "remote", ImplementationRef: "test.provider", Secret: []byte("secret"),
	})
	if !errors.Is(err, persistenceErr) || !errors.Is(err, revokeErr) {
		t.Fatalf("Create error = %v, want persistence and revocation errors", err)
	}
}


func TestConfigurationCreateStoresHostIssuedCredentialReference(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	provisioner := &configurationProvisionerStub{ref: "cred_host_issued"}
	service := NewConfigurationServiceWithProvisioner(store, nil, provisioner)

	created, err := service.Create(ctx, CreateConfigurationRequest{
		Name: "host-backed", Type: "remote", ImplementationRef: "test.provider",
		Secret: []byte("provider-secret"),
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.CredentialRef != "cred_host_issued" {
		t.Fatalf("credential ref = %q, want Host-issued ref", created.CredentialRef)
	}
	stored, err := store.GetByRef(ctx, created.Ref)
	if err != nil {
		t.Fatalf("GetByRef: %v", err)
	}
	if stored.CredentialRef != "cred_host_issued" {
		t.Fatalf("persisted credential ref = %q, want Host-issued ref", stored.CredentialRef)
	}
	if provisioner.revokeCalls != 0 {
		t.Fatalf("successful provisioning unexpectedly revoked %d times", provisioner.revokeCalls)
	}
}
