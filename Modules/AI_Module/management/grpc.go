package management

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"

	"pride-ai-module/configuration"
	aimanagementpb "pride-ai-module/pride/ai/management/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	ServiceName = "pride.ai.management.v1.ManagementControlPlaneService"
	ContractVersion = "v1"
	defaultPageSize = 50
	maximumPageSize = 100
	maximumCredentialSecretSize = 8 << 10
	maximumConnectionParameterEntries = 64
)

type ConfigurationReader interface {
	GetByRef(context.Context, string) (configuration.AIConfiguration, error)
	ListPage(context.Context, string, int) ([]configuration.AIConfiguration, error)
}

type ConfigurationManager interface {
	CreateHostManaged(context.Context, configuration.CreateConfigurationRequest) (configuration.AIConfiguration, error)
	Select(context.Context, string) (configuration.AIConfiguration, error)
}

// GRPCServer exposes the private Host-to-Module configuration management
// surface. Read responses are allow-listed; mutation responses never return
// connection parameters or credential payloads.
type GRPCServer struct {
	aimanagementpb.UnimplementedManagementControlPlaneServiceServer
	configurations ConfigurationReader
	manager ConfigurationManager
}

func NewGRPCServer(configurations ConfigurationReader, managers ...ConfigurationManager) *GRPCServer {
	server := &GRPCServer{configurations: configurations}
	if len(managers) > 0 {
		server.manager = managers[0]
	}
	return server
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
	return &aimanagementpb.GetConfigurationResponse{Configuration: toConfigurationMetadata(item)}, nil
}

func (s *GRPCServer) CreateConfiguration(
	ctx context.Context,
	req *aimanagementpb.CreateConfigurationRequest,
) (*aimanagementpb.CreateConfigurationResponse, error) {
	if s == nil {
		return nil, status.Error(codes.Unavailable, "configuration management is unavailable")
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "configuration create request is invalid")
	}
	// Clear secret bytes on every exit path, including validation and
	// availability failures.
	defer clear(req.CredentialSecret)
	if s.manager == nil {
		return nil, status.Error(codes.Unavailable, "configuration mutation is unavailable")
	}
	if strings.TrimSpace(req.GetName()) == "" ||
		strings.TrimSpace(req.GetType()) == "" ||
		strings.TrimSpace(req.GetImplementationRef()) == "" {
		return nil, status.Error(codes.InvalidArgument, "configuration name, type, and implementation are required")
	}
	if len(req.GetCredentialSecret()) > maximumCredentialSecretSize {
		return nil, status.Error(codes.InvalidArgument, "credential secret exceeds the allowed size")
	}
	if req.GetCredentialRef() != "" && len(req.GetCredentialSecret()) > 0 {
		return nil, status.Error(codes.InvalidArgument, "credential reference and secret are mutually exclusive")
	}

	parameters := map[string]any(nil)
	if req.GetConnectionParameters() != nil {
		parameters = req.GetConnectionParameters().AsMap()
		if !validConnectionParameters(parameters) {
			return nil, status.Error(codes.InvalidArgument, "connection parameters contain unsupported or sensitive fields")
		}
	}

	item, err := s.manager.CreateHostManaged(ctx, configuration.CreateConfigurationRequest{
		Name: req.GetName(),
		Type: req.GetType(),
		ImplementationRef: req.GetImplementationRef(),
		ConnectionParameters: parameters,
		CredentialRef: req.GetCredentialRef(),
		Secret: req.GetCredentialSecret(),
	})
	if err != nil {
		return nil, managementMutationError(err)
	}
	return &aimanagementpb.CreateConfigurationResponse{Configuration: toConfigurationMetadata(item)}, nil
}

func (s *GRPCServer) SelectConfiguration(
	ctx context.Context,
	req *aimanagementpb.SelectConfigurationRequest,
) (*aimanagementpb.SelectConfigurationResponse, error) {
	if s == nil || s.manager == nil {
		return nil, status.Error(codes.Unavailable, "configuration mutation is unavailable")
	}
	if req == nil || strings.TrimSpace(req.GetConfigurationRef()) == "" {
		return nil, status.Error(codes.InvalidArgument, "configuration reference is required")
	}
	item, err := s.manager.Select(ctx, req.GetConfigurationRef())
	if err != nil {
		return nil, managementMutationError(err)
	}
	return &aimanagementpb.SelectConfigurationResponse{Configuration: toConfigurationMetadata(item)}, nil
}

func validConnectionParameters(parameters map[string]any) bool {
	entries := 0
	var visit func(any) bool
	visit = func(value any) bool {
		switch typed := value.(type) {
		case map[string]any:
			for key, nested := range typed {
				entries++
				if entries > maximumConnectionParameterEntries || sensitiveParameterName(key) || !visit(nested) {
					return false
				}
			}
		case []any:
			for _, nested := range typed {
				if !visit(nested) {
					return false
				}
			}
		}
		return true
	}
	return visit(parameters)
}

func sensitiveParameterName(key string) bool {
	normalized := strings.ToLower(strings.NewReplacer("_", "", "-", "", ".", "").Replace(key))
	for _, marker := range []string{"apikey", "secret", "password", "authorization", "credential", "accesskey", "privatekey", "refreshtoken", "accesstoken"} {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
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

func managementMutationError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, "configuration mutation was canceled")
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "configuration mutation deadline exceeded")
	case errors.Is(err, configuration.ErrConfigurationRefNotFound):
		return status.Error(codes.NotFound, "configuration was not found")
	case errors.Is(err, configuration.ErrHostCredentialProvisionerUnavailable):
		return status.Error(codes.FailedPrecondition, "Host credential provisioning is required")
	default:
		return status.Error(codes.Internal, "configuration mutation failed")
	}
}
