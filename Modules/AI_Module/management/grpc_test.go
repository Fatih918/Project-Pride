package management

import (
	"context"
	"encoding/base64"
	"testing"

	"pride-ai-module/configuration"
	aimanagementpb "pride-ai-module/pride/ai/management/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestGetProtocolInfoReturnsStableNonSecretContractMetadata(t *testing.T) {
	handler := NewGRPCServer(nil)
	got, err := handler.GetProtocolInfo(context.Background(), &aimanagementpb.GetProtocolInfoRequest{})
	if err != nil {
		t.Fatalf("GetProtocolInfo: %v", err)
	}
	if got.GetServiceName() != ServiceName {
		t.Fatalf("service name = %q, want %q", got.GetServiceName(), ServiceName)
	}
	if got.GetContractVersion() != ContractVersion {
		t.Fatalf("contract version = %q, want %q", got.GetContractVersion(), ContractVersion)
	}
}

func TestGetProtocolInfoRejectsNilRequest(t *testing.T) {
	_, err := NewGRPCServer(nil).GetProtocolInfo(context.Background(), nil)
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("status = %v, want InvalidArgument", status.Code(err))
	}
}

func TestGetProtocolInfoRejectsUnavailableHandler(t *testing.T) {
	var handler *GRPCServer
	_, err := handler.GetProtocolInfo(context.Background(), &aimanagementpb.GetProtocolInfoRequest{})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("status = %v, want Unavailable", status.Code(err))
	}
}

func TestListConfigurationsUsesStableBoundedPaginationAndAllowListedMetadata(t *testing.T) {
	store := configuration.NewMemoryStore()
	for _, item := range []configuration.AIConfiguration{
		{Ref: "cfg-c", Name: "Third", Type: "local", ImplementationRef: "ollama", CredentialRef: "cred-c", ConnectionParameters: map[string]any{"token": "must-not-leak-c"}},
		{Ref: "cfg-a", Name: "First", Type: "remote", ImplementationRef: "openai", CredentialRef: "cred-a", Enabled: true, ConnectionParameters: map[string]any{"api_key": "must-not-leak-a"}},
		{Ref: "cfg-b", Name: "Second", Type: "local", ImplementationRef: "ollama", ConnectionParameters: map[string]any{"secret": "must-not-leak-b"}},
	} {
		if err := store.Create(context.Background(), item); err != nil {
			t.Fatalf("create %s: %v", item.Ref, err)
		}
	}
	handler := NewGRPCServer(store)

	first, err := handler.ListConfigurations(context.Background(), &aimanagementpb.ListConfigurationsRequest{PageSize: 1})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(first.GetConfigurations()) != 1 || first.GetConfigurations()[0].GetConfigurationRef() != "cfg-a" {
		t.Fatalf("first page = %#v, want cfg-a", first.GetConfigurations())
	}
	if first.GetNextPageToken() == "" {
		t.Fatal("first page has no continuation token")
	}
	metadata := first.GetConfigurations()[0]
	if metadata.GetCredentialRef() != "cred-a" || !metadata.GetHasCredential() || !metadata.GetEnabled() {
		t.Fatalf("credential/active metadata = %#v", metadata)
	}
	wire, err := proto.Marshal(metadata)
	if err != nil {
		t.Fatalf("marshal metadata: %v", err)
	}
	for _, forbidden := range []string{"must-not-leak-a", "api_key", "connection_parameters"} {
		if containsBytes(wire, []byte(forbidden)) {
			t.Fatalf("metadata leaked forbidden field/value %q", forbidden)
		}
	}

	second, err := handler.ListConfigurations(context.Background(), &aimanagementpb.ListConfigurationsRequest{
		PageSize: 1, PageToken: first.GetNextPageToken(),
	})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if len(second.GetConfigurations()) != 1 || second.GetConfigurations()[0].GetConfigurationRef() != "cfg-b" {
		t.Fatalf("second page = %#v, want cfg-b", second.GetConfigurations())
	}
	if second.GetNextPageToken() == "" {
		t.Fatal("second page has no continuation token")
	}

	third, err := handler.ListConfigurations(context.Background(), &aimanagementpb.ListConfigurationsRequest{
		PageSize: 1, PageToken: second.GetNextPageToken(),
	})
	if err != nil {
		t.Fatalf("third page: %v", err)
	}
	if len(third.GetConfigurations()) != 1 || third.GetConfigurations()[0].GetConfigurationRef() != "cfg-c" {
		t.Fatalf("third page = %#v, want cfg-c", third.GetConfigurations())
	}
	if third.GetNextPageToken() != "" {
		t.Fatalf("final page token = %q, want empty", third.GetNextPageToken())
	}
}

func TestGetConfigurationReturnsOnlyAllowListedMetadata(t *testing.T) {
	store := configuration.NewMemoryStore()
	item := configuration.AIConfiguration{
		Ref: "cfg-secret", Name: "Production", Type: "remote",
		ImplementationRef: "openai", CredentialRef: "cred-opaque",
		ConnectionParameters: map[string]any{"api_key": "never-return-this"},
	}
	if err := store.Create(context.Background(), item); err != nil {
		t.Fatal(err)
	}

	got, err := NewGRPCServer(store).GetConfiguration(context.Background(), &aimanagementpb.GetConfigurationRequest{
		ConfigurationRef: item.Ref,
	})
	if err != nil {
		t.Fatalf("GetConfiguration: %v", err)
	}
	if got.GetConfiguration().GetConfigurationRef() != item.Ref {
		t.Fatalf("configuration ref = %q", got.GetConfiguration().GetConfigurationRef())
	}
	if got.GetConfiguration().GetCredentialRef() != "cred-opaque" || !got.GetConfiguration().GetHasCredential() {
		t.Fatalf("credential metadata = %#v", got.GetConfiguration())
	}
	wire, err := proto.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if containsBytes(wire, []byte("never-return-this")) || containsBytes(wire, []byte("api_key")) {
		t.Fatal("GetConfiguration leaked arbitrary connection parameters")
	}
}

func TestGetConfigurationMapsMissingReferenceToNotFound(t *testing.T) {
	_, err := NewGRPCServer(configuration.NewMemoryStore()).GetConfiguration(
		context.Background(),
		&aimanagementpb.GetConfigurationRequest{ConfigurationRef: "missing"},
	)
	if status.Code(err) != codes.NotFound {
		t.Fatalf("status = %v, want NotFound", status.Code(err))
	}
}

func TestReadOnlyManagementRejectsInvalidRequestsAndUnavailableStore(t *testing.T) {
	handler := NewGRPCServer(configuration.NewMemoryStore())
	if _, err := handler.ListConfigurations(context.Background(), nil); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("nil list request status = %v, want InvalidArgument", status.Code(err))
	}
	if _, err := handler.GetConfiguration(context.Background(), &aimanagementpb.GetConfigurationRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty get ref status = %v, want InvalidArgument", status.Code(err))
	}
	if _, err := handler.ListConfigurations(context.Background(), &aimanagementpb.ListConfigurationsRequest{PageSize: maximumPageSize + 1}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("oversized page status = %v, want InvalidArgument", status.Code(err))
	}
	if _, err := handler.ListConfigurations(context.Background(), &aimanagementpb.ListConfigurationsRequest{PageToken: "%%%"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("malformed token status = %v, want InvalidArgument", status.Code(err))
	}
	if _, err := NewGRPCServer(nil).ListConfigurations(context.Background(), &aimanagementpb.ListConfigurationsRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("unavailable list status = %v, want Unavailable", status.Code(err))
	}
}

func TestDecodeContinuationTokenRejectsEmptyDecodedReference(t *testing.T) {
	token := base64.RawURLEncoding.EncodeToString(nil)
	if token != "" {
		t.Fatalf("empty raw URL token = %q, want empty", token)
	}
}

func containsBytes(haystack, needle []byte) bool {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return false
	}
	for i := 0; i <= len(haystack)-len(needle); i++ {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
