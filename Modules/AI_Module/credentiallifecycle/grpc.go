package credentiallifecycle

import (
	"context"
	"errors"

	credentiallifecyclepb "pride-ai-module/pride/credentials/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"pride-ai-module/credential"
)

// GRPCServer implements the private Host-to-Module control-plane service.
// Register it only on the dedicated mTLS listener created by server package.
type GRPCServer struct {
	credentiallifecyclepb.UnimplementedCredentialLifecycleServiceServer
	service *PayloadService
}

func NewGRPCServer(service *PayloadService) (*GRPCServer, error) {
	if service == nil {
		return nil, ErrInvalidService
	}
	return &GRPCServer{service: service}, nil
}

func (s *GRPCServer) DeleteCredentialPayload(
	ctx context.Context,
	req *credentiallifecyclepb.DeleteCredentialPayloadRequest,
) (*credentiallifecyclepb.DeleteCredentialPayloadResponse, error) {
	if s == nil || s.service == nil {
		return nil, status.Error(codes.Unavailable, "credential lifecycle service is unavailable")
	}
	if req == nil || req.GetCredentialRef() == "" {
		return nil, status.Error(codes.InvalidArgument, "credential lifecycle request is invalid")
	}
	if err := s.service.DeleteCredential(ctx, req.GetCredentialRef()); err != nil {
		switch {
		case errors.Is(err, context.Canceled):
			return nil, status.Error(codes.Canceled, "credential deletion was canceled")
		case errors.Is(err, context.DeadlineExceeded):
			return nil, status.Error(codes.DeadlineExceeded, "credential deletion deadline exceeded")
		case errors.Is(err, ErrInvalidRequest):
			return nil, status.Error(codes.InvalidArgument, "credential lifecycle request is invalid")
		case errors.Is(err, credential.ErrInUse):
			return nil, status.Error(codes.FailedPrecondition, "credential is still referenced by an AI configuration")
		case errors.Is(err, credential.ErrNotFound):
			// Defensive: DeleteIdempotent already treats ErrNotFound as success.
			return &credentiallifecyclepb.DeleteCredentialPayloadResponse{}, nil
		default:
			return nil, status.Error(codes.Internal, "credential payload deletion failed")
		}
	}
	return &credentiallifecyclepb.DeleteCredentialPayloadResponse{}, nil
}
