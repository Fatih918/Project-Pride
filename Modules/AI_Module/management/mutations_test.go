package management

import (
	"bytes"
	"context"
	"testing"

	"pride-ai-module/configuration"
	aimanagementpb "pride-ai-module/pride/ai/management/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

type managementHostProvisioner struct {
	createdSecret []byte
	createCalls int
	revokeCalls int
}

func (p *managementHostProvisioner) Create(_ context.Context, secret []byte) (string, error) {
	p.createCalls++
	p.createdSecret = append([]byte(nil), secret...)
	return "host-issued-credential-ref", nil
}

func (p *managementHostProvisioner) RevokeCredential(context.Context, string) error {
	p.revokeCalls++
	return nil
}

func TestCreateConfigurationUsesHostProvisioningAndReturnsOnlyMetadata(t *testing.T) {
	ctx := context.Background()
	store := configuration.NewMemoryStore()
	provisioner := &managementHostProvisioner{}
	manager := configuration.NewConfigurationServiceWithProvisioner(store, nil, provisioner)
	handler := NewGRPCServer(store, manager)
	secret := []byte("provider-secret-must-not-leak")
	parameters, err := structpb.NewStruct(map[string]any{"model": "gpt-test", "endpoint": "https://provider.example"})
	if err != nil {
		t.Fatal(err)
	}
	request := &aimanagementpb.CreateConfigurationRequest{
		Name: "Production", Type: "remote", ImplementationRef: "openai",
		ConnectionParameters: parameters, CredentialSecret: append([]byte(nil), secret...),
	}

	response, err := handler.CreateConfiguration(ctx, request)
	if err != nil {
		t.Fatalf("CreateConfiguration: %v", err)
	}
	metadata := response.GetConfiguration()
	if metadata == nil || metadata.GetConfigurationRef() == "" {
		t.Fatalf("configuration metadata = %#v", metadata)
	}
	if metadata.GetCredentialRef() != "host-issued-credential-ref" || !metadata.GetHasCredential() {
		t.Fatalf("credential metadata = %#v", metadata)
	}
	if metadata.GetEnabled() {
		t.Fatal("new configuration must remain unselected")
	}
	if provisioner.createCalls != 1 || !bytes.Equal(provisioner.createdSecret, secret) {
		t.Fatalf("Host provisioner calls=%d secret=%q", provisioner.createCalls, provisioner.createdSecret)
	}
	if !bytes.Equal(request.GetCredentialSecret(), make([]byte, len(secret))) {
		t.Fatal("request secret buffer was not zeroed after handling")
	}

	stored, err := store.GetByRef(ctx, metadata.GetConfigurationRef())
	if err != nil {
		t.Fatalf("GetByRef: %v", err)
	}
	if stored.ConnectionParameters["model"] != "gpt-test" {
		t.Fatalf("connection parameters were not persisted: %#v", stored.ConnectionParameters)
	}
	if stored.CredentialRef != "host-issued-credential-ref" {
		t.Fatalf("stored credential ref = %q", stored.CredentialRef)
	}
	wire, err := proto.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(wire, secret) || bytes.Contains(wire, []byte("connection_parameters")) {
		t.Fatal("create response exposed secret material or connection parameters")
	}
}

func TestCreateConfigurationRejectsSensitiveConnectionParameterKeys(t *testing.T) {
	store := configuration.NewMemoryStore()
	provisioner := &managementHostProvisioner{}
	manager := configuration.NewConfigurationServiceWithProvisioner(store, nil, provisioner)
	parameters, err := structpb.NewStruct(map[string]any{
		"model": "gpt-test",
		"nested": map[string]any{"api_key": "should-not-be-here"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewGRPCServer(store, manager).CreateConfiguration(context.Background(), &aimanagementpb.CreateConfigurationRequest{
		Name: "Production", Type: "remote", ImplementationRef: "openai", ConnectionParameters: parameters,
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("status = %v, want InvalidArgument", status.Code(err))
	}
	if provisioner.createCalls != 0 {
		t.Fatalf("Host provisioning calls = %d, want 0", provisioner.createCalls)
	}
}

func TestCreateConfigurationFailsClosedWithoutHostProvisioner(t *testing.T) {
	store := configuration.NewMemoryStore()
	manager := configuration.NewConfigurationService(store, nil)
	_, err := NewGRPCServer(store, manager).CreateConfiguration(context.Background(), &aimanagementpb.CreateConfigurationRequest{
		Name: "Production", Type: "remote", ImplementationRef: "openai", CredentialSecret: []byte("secret"),
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("status = %v, want FailedPrecondition", status.Code(err))
	}
	items, err := store.ListPage(context.Background(), "", 10)
	if err != nil {
		t.Fatalf("ListPage: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("configurations created without Host provisioner: %#v", items)
	}
}

func TestCreateConfigurationRejectsOversizedSecretAndConflictingCredentialInputs(t *testing.T) {
	store := configuration.NewMemoryStore()
	provisioner := &managementHostProvisioner{}
	manager := configuration.NewConfigurationServiceWithProvisioner(store, nil, provisioner)
	handler := NewGRPCServer(store, manager)

	_, err := handler.CreateConfiguration(context.Background(), &aimanagementpb.CreateConfigurationRequest{
		Name: "Production", Type: "remote", ImplementationRef: "openai",
		CredentialSecret: bytes.Repeat([]byte("x"), maximumCredentialSecretSize+1),
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("oversized secret status = %v, want InvalidArgument", status.Code(err))
	}

	_, err = handler.CreateConfiguration(context.Background(), &aimanagementpb.CreateConfigurationRequest{
		Name: "Production", Type: "remote", ImplementationRef: "openai",
		CredentialRef: "existing-ref", CredentialSecret: []byte("secret"),
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("conflicting credential status = %v, want InvalidArgument", status.Code(err))
	}
	if provisioner.createCalls != 0 {
		t.Fatalf("Host provisioning calls = %d, want 0", provisioner.createCalls)
	}
}

func TestSelectConfigurationPersistsSelectionAndMapsMissingReference(t *testing.T) {
	ctx := context.Background()
	store := configuration.NewMemoryStore()
	manager := configuration.NewConfigurationService(store, nil)
	created, err := manager.Create(ctx, configuration.CreateConfigurationRequest{
		Name: "Local", Type: "local", ImplementationRef: "ollama",
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewGRPCServer(store, manager)

	response, err := handler.SelectConfiguration(ctx, &aimanagementpb.SelectConfigurationRequest{
		ConfigurationRef: created.Ref,
	})
	if err != nil {
		t.Fatalf("SelectConfiguration: %v", err)
	}
	if response.GetConfiguration().GetConfigurationRef() != created.Ref || !response.GetConfiguration().GetEnabled() {
		t.Fatalf("selected metadata = %#v", response.GetConfiguration())
	}
	active, err := store.GetActive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if active.Ref != created.Ref {
		t.Fatalf("active ref = %q, want %q", active.Ref, created.Ref)
	}

	_, err = handler.SelectConfiguration(ctx, &aimanagementpb.SelectConfigurationRequest{ConfigurationRef: "missing"})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("missing reference status = %v, want NotFound", status.Code(err))
	}
}

func TestConfigurationMutationsRejectUnavailableManagerAndNilRequests(t *testing.T) {
	handler := NewGRPCServer(configuration.NewMemoryStore())
	_, err := handler.CreateConfiguration(context.Background(), &aimanagementpb.CreateConfigurationRequest{})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("create status = %v, want Unavailable", status.Code(err))
	}
	_, err = handler.SelectConfiguration(context.Background(), &aimanagementpb.SelectConfigurationRequest{})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("select status = %v, want Unavailable", status.Code(err))
	}

	manager := configuration.NewConfigurationService(configuration.NewMemoryStore(), nil)
	handler = NewGRPCServer(configuration.NewMemoryStore(), manager)
	_, err = handler.CreateConfiguration(context.Background(), nil)
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("nil create status = %v, want InvalidArgument", status.Code(err))
	}
	_, err = handler.SelectConfiguration(context.Background(), nil)
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("nil select status = %v, want InvalidArgument", status.Code(err))
	}
}
