package management

import (
	"context"

	aimanagementpb "pride-ai-module/pride/ai/management/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	ServiceName      = "pride.ai.management.v1.ManagementControlPlaneService"
	ContractVersion = "v1"
)

// GRPCServer exposes only non-secret management protocol metadata in M2.7.1.
// Configuration and credential operations are added in later milestones.
type GRPCServer struct {
	aimanagementpb.UnimplementedManagementControlPlaneServiceServer
}

func NewGRPCServer() *GRPCServer {
	return &GRPCServer{}
}

func (s *GRPCServer) GetProtocolInfo(
	_ context.Context,
	req *aimanagementpb.GetProtocolInfoRequest,
) (*aimanagementpb.GetProtocolInfoResponse, error) {
	if s == nil {
		return nil, status.Error(codes.Unavailable, "management control plane is unavailable")
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "management protocol request is invalid")
	}
	return &aimanagementpb.GetProtocolInfoResponse{
		ServiceName: ServiceName,
		ContractVersion: ContractVersion,
	}, nil
}
