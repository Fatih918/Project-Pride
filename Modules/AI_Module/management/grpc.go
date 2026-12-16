package management

import (
	"context"
	"encoding/base64"
	"errors"

	"pride-ai-module/configuration"
	aimanagementpb "pride-ai-module/pride/ai/management/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	ServiceName      = "pride.ai.management.v1.ManagementControlPlaneService"
	ContractVersion  = "v1"
	defaultPageSize  = 50
	maximumPageSize  = 100
)

type ConfigurationReader interface {
	GetByRef(context.Context, string) (configuration.AIConfiguration, error)
	ListPage(context.Context, string, int) ([]configuration.AIConfiguration, error)
}

// GRPCServer exposes protocol metadata and an allow-listed, read-only view of
// AI configuration state. It never returns connection parameters or payloads.
type GRPCServer struct {
	aimanagementpb.UnimplementedManagementControlPlaneServiceServer
	configurations ConfigurationReader
	manager        ConfigurationManager
}

func NewGRPCServer(configurations ConfigurationReader) *GRPCServer {
	return &GRPCServer{configurations: configurations}
}

// NewGRPCServerWithManager enables the mutation RPCs only when an explicit
// configuration service is supplied by the composition root.
func NewGRPCServerWithManager(configurations ConfigurationReader, manager ConfigurationManager) *GRPCServer {
	return &GRPCServer{configurations: configurations, manager: manager}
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

func (s *GRPCServer) ListConfigurations(
	ctx context.Context,
	req *aimanagementpb.ListConfigurationsRequest,
) (*aimanagementpb.ListConfigurationsResponse, error) {
	if s == nil || s.configurations == nil {
		return nil, status.Error(codes.Unavailable, "configuration management is unavailable")
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "configuration list request is invalid")
	}

	pageSize := int(req.GetPageSize())
	if pageSize == 0 {
		pageSize = defaultPageSize
	}
	if pageSize < 1 || pageSize > maximumPageSize {
		return nil, status.Error(codes.InvalidArgument, "configuration page size is out of range")
	}

	afterRef := ""
	if token := req.GetPageToken(); token != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || len(decoded) == 0 {
			return nil, status.Error(codes.InvalidArgument, "configuration page token is invalid")
		}
		afterRef = string(decoded)
	}

	items, err := s.configurations.ListPage(ctx, afterRef, pageSize+1)
	if err != nil {
		return nil, managementReadError(err)
	}

	response := &aimanagementpb.ListConfigurationsResponse{}
	if len(items) > pageSize {
		items = items[:pageSize]
		response.NextPageToken = base64.RawURLEncoding.EncodeToString([]byte(items[len(items)-1].Ref))
	}
	response.Configurations = make([]*aimanagementpb.ConfigurationMetadata, 0, len(items))
	for _, item := range items {
		response.Configurations = append(response.Configurations, toConfigurationMetadata(item))
	}
	return response, nil
}

func (s *GRPCServer) GetConfiguration(
	ctx context.Context,
	req *aimanagementpb.GetConfigurationRequest,
) (*aimanagementpb.GetConfigurationResponse, error) {
	if s == nil || s.configurations == nil {
		return nil, status.Error(codes.Unavailable, "configuration management is unavailable")
	}
	if req == nil || req.GetConfigurationRef() == "" {
		return nil, status.Error(codes.InvalidArgument, "configuration reference is required")
	}

	item, err := s.configurations.GetByRef(ctx, req.GetConfigurationRef())
	if err != nil {
		return nil, managementReadError(err)
	}
	return &aimanagementpb.GetConfigurationResponse{
		Configuration: toConfigurationMetadata(item),
	}, nil
}

func toConfigurationMetadata(item configuration.AIConfiguration) *aimanagementpb.ConfigurationMetadata {
	return &aimanagementpb.ConfigurationMetadata{
		ConfigurationRef: item.Ref,
		Name: item.Name,
		Type: item.Type,
		ImplementationRef: item.ImplementationRef,
		Enabled: item.Enabled,
		CredentialRef: item.CredentialRef,
		HasCredential: item.CredentialRef != "",
	}
}

func managementReadError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, "configuration read was canceled")
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "configuration read deadline exceeded")
	case errors.Is(err, configuration.ErrConfigurationRefNotFound):
		return status.Error(codes.NotFound, "configuration was not found")
	default:
		return status.Error(codes.Internal, "configuration read failed")
	}
}
