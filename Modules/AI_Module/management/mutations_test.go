package management

import (
	"bytes"
	"context"
	"testing"

	"pride-ai-module/configuration"
	"pride-ai-module/credential"
	aimanagementpb "pride-ai-module/pride/ai/management/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type mutationProvisioner struct {
	secret []byte
	calls  int
}

func (p *mutationProvisioner) Create(_ context.Context, secret []byte) (string, error) {
	p.calls++
	p.secret = append([]byte(nil), secret...)
	return "host-credential-ref", nil
}

func (p *mutationProvisioner) RevokeCredential(context.Context, string) error { return nil }

func newMutationServer() (*GRPCServer, *configuration.MemoryStore, *mutationProvisioner) {
	store := configuration.NewMemoryStore()
	provisioner := &mutationProvisioner{}
	credentials := credential.NewService(credential.NewMemoryStore())
	manager := configuration.NewConfigurationServiceWithProvisioner(store, credentials, provisioner)
	return NewGRPCServerWithManager(store, manager), store, provisioner
}

func TestCreateConfigurationUsesHostProvisionerAndReturnsMetadataOnly(t *testing.T) {
	server, store, provisioner := newMutationServer()
	secret := []byte("sensitive-provider-secret")
	response, err := server.CreateConfiguration(context.Background(), &aimanagementpb.CreateConfigurationRequest{
		Name: "Primary Gemini",
		Type: "remote",
		ImplementationRef: "gemini",
		ConnectionParameters: map[string]string{"model": "gemini-test"},
		Secret: secret,
	})
	if err != nil {
		t.Fatalf("CreateConfiguration() error = %v", err)
	}
	if provisioner.calls != 1 || !bytes.Equal(provisioner.secret, []byte("sensitive-provider-secret")) {
		t.Fatalf("Host provisioner did not receive the supplied secret")
	}
	if !bytes.Equal(secret, make([]byte, len(secret))) {
		t.Fatal("inbound secret buffer was not cleared")
	}
	metadata := response.GetConfiguration()
	if metadata == nil || metadata.GetConfigurationRef() == "" {
		t.Fatalf("configuration metadata missing: %#v", metadata)
	}
	if metadata.GetCredentialRef() != "host-credential-ref" || !metadata.GetHasCredential() {
		t.Fatalf("Host-issued credential reference missing: %#v", metadata)
	}
	if metadata.GetEnabled() {
		t.Fatal("new configuration must remain disabled until explicitly selected")
	}
	stored, err := store.GetByRef(context.Background(), metadata.GetConfigurationRef())
	if err != nil {
		t.Fatalf("GetByRef() error = %v", err)
	}
	if stored.ConnectionParameters["model"] != "gemini-test" {
		t.Fatalf("model parameter not persisted: %#v", stored.ConnectionParameters)
	}
}

func TestCreateConfigurationRejectsUnsafeParametersBeforeProvisioning(t *testing.T) {
	server, _, provisioner := newMutationServer()
	_, err := server.CreateConfiguration(context.Background(), &aimanagementpb.CreateConfigurationRequest{
		Name: "Unsafe",
		Type: "remote",
		ImplementationRef: "openai",
		ConnectionParameters: map[string]string{"model": "gpt-test", "api_key": "must-not-be-here"},
		Secret: []byte("secret"),
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("status = %v, want InvalidArgument (err=%v)", status.Code(err), err)
	}
	if provisioner.calls != 0 {
		t.Fatal("unsafe request reached Host credential provisioning")
	}
}

func TestCreateConfigurationRejectsLocalCredential(t *testing.T) {
	server, _, provisioner := newMutationServer()
	_, err := server.CreateConfiguration(context.Background(), &aimanagementpb.CreateConfigurationRequest{
		Name: "Local",
		Type: "local",
		ImplementationRef: "ollama",
		ConnectionParameters: map[string]string{"model": "qwen3:1.7b"},
		Secret: []byte("not-allowed"),
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("status = %v, want InvalidArgument (err=%v)", status.Code(err), err)
	}
	if provisioner.calls != 0 {
		t.Fatal("local runtime secret unexpectedly reached Host provisioning")
	}
}

func TestSelectConfigurationChangesActiveConfiguration(t *testing.T) {
	server, store, _ := newMutationServer()
	created, err := server.CreateConfiguration(context.Background(), &aimanagementpb.CreateConfigurationRequest{
		Name: "Local model",
		Type: "local",
		ImplementationRef: "ollama",
		ConnectionParameters: map[string]string{"model": "qwen3:1.7b"},
	})
	if err != nil {
		t.Fatalf("CreateConfiguration() error = %v", err)
	}
	ref := created.GetConfiguration().GetConfigurationRef()
	selected, err := server.SelectConfiguration(context.Background(), &aimanagementpb.SelectConfigurationRequest{
		ConfigurationRef: ref,
	})
	if err != nil {
		t.Fatalf("SelectConfiguration() error = %v", err)
	}
	if selected.GetConfiguration() == nil || !selected.GetConfiguration().GetEnabled() {
		t.Fatalf("selected metadata is not enabled: %#v", selected.GetConfiguration())
	}
	active, err := store.GetActive(context.Background())
	if err != nil {
		t.Fatalf("GetActive() error = %v", err)
	}
	if active.Ref != ref {
		t.Fatalf("active ref = %q, want %q", active.Ref, ref)
	}
}

func TestMutationRPCsFailClosedWithoutManager(t *testing.T) {
	server := NewGRPCServer(configuration.NewMemoryStore())
	if _, err := server.CreateConfiguration(context.Background(), &aimanagementpb.CreateConfigurationRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("CreateConfiguration status = %v, want Unavailable", status.Code(err))
	}
	if _, err := server.SelectConfiguration(context.Background(), &aimanagementpb.SelectConfigurationRequest{ConfigurationRef: "ref"}); status.Code(err) != codes.Unavailable {
		t.Fatalf("SelectConfiguration status = %v, want Unavailable", status.Code(err))
	}
}
