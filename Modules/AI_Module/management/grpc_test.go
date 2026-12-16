package management

import (
	"context"
	"testing"

	aimanagementpb "pride-ai-module/pride/ai/management/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestGetProtocolInfoReturnsStableNonSecretContractMetadata(t *testing.T) {
	handler := NewGRPCServer()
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
	_, err := NewGRPCServer().GetProtocolInfo(context.Background(), nil)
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
