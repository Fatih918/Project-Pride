package management

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"pride-ai-module/configuration"
	"pride-ai-module/credential"
	aimanagementpb "pride-ai-module/pride/ai/management/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const maximumManagementSecretBytes = 8 << 10

// ConfigurationManager is the mutation boundary. Production composition must
// provide a ConfigurationService wired to Host-backed credential provisioning.
type ConfigurationManager interface {
	Create(context.Context, configuration.CreateConfigurationRequest) (configuration.AIConfiguration, error)
	Select(context.Context, string) (configuration.AIConfiguration, error)
}

func (s *GRPCServer) CreateConfiguration(
	ctx context.Context,
	req *aimanagementpb.CreateConfigurationRequest,
) (*aimanagementpb.CreateConfigurationResponse, error) {
	if s == nil || s.manager == nil {
		return nil, status.Error(codes.Unavailable, "configuration mutation is unavailable")
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "configuration create request is invalid")
	}
	defer clear(req.Secret)
	createRequest, err := validatedCreateRequest(req)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	// The RPC request owns this secret buffer. Clear it immediately after the
	// synchronous provisioning/persistence path returns.
	defer clear(createRequest.Secret)

	created, err := s.manager.Create(ctx, createRequest)
	if err != nil {
		return nil, managementMutationError(err)
	}
	return &aimanagementpb.CreateConfigurationResponse{
		Configuration: toConfigurationMetadata(created),
	}, nil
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
	selected, err := s.manager.Select(ctx, req.GetConfigurationRef())
	if err != nil {
		return nil, managementMutationError(err)
	}
	return &aimanagementpb.SelectConfigurationResponse{
		Configuration: toConfigurationMetadata(selected),
	}, nil
}

func validatedCreateRequest(req *aimanagementpb.CreateConfigurationRequest) (configuration.CreateConfigurationRequest, error) {
	if strings.TrimSpace(req.GetName()) == "" {
		return configuration.CreateConfigurationRequest{}, errors.New("configuration name is required")
	}
	if strings.TrimSpace(req.GetType()) == "" {
		return configuration.CreateConfigurationRequest{}, errors.New("configuration type is required")
	}
	if strings.TrimSpace(req.GetImplementationRef()) == "" {
		return configuration.CreateConfigurationRequest{}, errors.New("implementation reference is required")
	}
	if len(req.GetSecret()) > maximumManagementSecretBytes {
		return configuration.CreateConfigurationRequest{}, fmt.Errorf("credential secret exceeds %d bytes", maximumManagementSecretBytes)
	}
	if req.GetCredentialRef() != "" && len(req.GetSecret()) != 0 {
		return configuration.CreateConfigurationRequest{}, errors.New("credential reference and secret must not both be provided")
	}

	parameters := req.GetConnectionParameters()
	for key := range parameters {
		if key != "model" && key != "endpoint" {
			return configuration.CreateConfigurationRequest{}, fmt.Errorf("unsupported non-secret connection parameter %q", key)
		}
	}
	model := strings.TrimSpace(parameters["model"])
	if model == "" {
		return configuration.CreateConfigurationRequest{}, errors.New("connection parameter model is required")
	}

	switch req.GetImplementationRef() {
	case "gemini":
		if req.GetType() != "remote" {
			return configuration.CreateConfigurationRequest{}, errors.New("Gemini configuration type must be remote")
		}
		if _, exists := parameters["endpoint"]; exists {
			return configuration.CreateConfigurationRequest{}, errors.New("Gemini does not accept a configurable endpoint")
		}
		if len(req.GetSecret()) == 0 && req.GetCredentialRef() == "" {
			return configuration.CreateConfigurationRequest{}, errors.New("Gemini credential secret or reference is required")
		}
	case "openai":
		if req.GetType() != "remote" {
			return configuration.CreateConfigurationRequest{}, errors.New("OpenAI configuration type must be remote")
		}
		if len(req.GetSecret()) == 0 && req.GetCredentialRef() == "" {
			return configuration.CreateConfigurationRequest{}, errors.New("OpenAI credential secret or reference is required")
		}
	case "ollama":
		if req.GetType() != "local" {
			return configuration.CreateConfigurationRequest{}, errors.New("Ollama configuration type must be local")
		}
		if len(req.GetSecret()) != 0 || req.GetCredentialRef() != "" {
			return configuration.CreateConfigurationRequest{}, errors.New("Ollama local runtime does not accept credentials")
		}
	default:
		return configuration.CreateConfigurationRequest{}, fmt.Errorf("unsupported AI implementation %q", req.GetImplementationRef())
	}

	connectionParameters := make(map[string]any, len(parameters))
	for key, value := range parameters {
		connectionParameters[key] = value
	}
	return configuration.CreateConfigurationRequest{
		Name: req.GetName(),
		Type: req.GetType(),
		ImplementationRef: req.GetImplementationRef(),
		ConnectionParameters: connectionParameters,
		CredentialRef: req.GetCredentialRef(),
		Secret: append([]byte(nil), req.GetSecret()...),
	}, nil
}

func managementMutationError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, "configuration mutation was canceled")
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "configuration mutation deadline exceeded")
	case errors.Is(err, configuration.ErrConfigurationRefNotFound):
		return status.Error(codes.NotFound, "configuration was not found")
	case errors.Is(err, configuration.ErrConfigurationAlreadyExists):
		return status.Error(codes.AlreadyExists, "configuration already exists")
	case errors.Is(err, credential.ErrNotFound):
		return status.Error(codes.FailedPrecondition, "credential reference is unavailable")
	default:
		return status.Error(codes.Internal, "configuration mutation failed")
	}
}

var _ ConfigurationManager = (*configuration.ConfigurationService)(nil)
