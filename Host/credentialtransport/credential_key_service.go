package credentialtransport

import (
	"context"
	"errors"

	"pride-host/credentialkeys"
	"pride-host/credentiallifecycle"
	"pride-host/credentialledger"
	cryptographypb "pride-host/credentialtransport/gen/pride/cryptography/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// CredentialKeyServiceServer adapts the canonical protobuf contract to the
// Host-owned cryptographic service. Register it only on the authenticated
// Unix-socket gRPC server.
type CredentialKeyServiceServer struct {
	cryptographypb.UnimplementedCredentialKeyServiceServer
	service *credentialkeys.Service
	provisioning *credentialkeys.ProvisioningService
	lifecycle *credentiallifecycle.Coordinator
}

func NewCredentialKeyServiceServer(service *credentialkeys.Service, provisioning ...*credentialkeys.ProvisioningService) (*CredentialKeyServiceServer, error) {
	if service == nil {
		return nil, errors.New("credential key service must not be nil")
	}
	if len(provisioning) > 1 {
		return nil, errors.New("at most one provisioning service may be supplied")
	}
	server := &CredentialKeyServiceServer{service: service}
	if len(provisioning) == 1 {
		if provisioning[0] == nil {
			return nil, errors.New("provisioning service must not be nil when supplied")
		}
		server.provisioning = provisioning[0]
	}
	return server, nil
}


 
// NewCredentialKeyServiceServerWithLifecycle constructs the private credential
// key RPC adapter with the Host-owned provisioning coordinator. The ordinary
// constructor remains available for deployments/tests that expose only key
// operations; provisioning RPCs fail closed unless this constructor is used.
func NewCredentialKeyServiceServerWithLifecycle(
	service *credentialkeys.Service,
	provisioning *credentialkeys.ProvisioningService,
	lifecycle *credentiallifecycle.Coordinator,
) (*CredentialKeyServiceServer, error) {
	if service == nil || provisioning == nil || lifecycle == nil {
		return nil, errors.New("credential key, provisioning, and lifecycle services are required")
	}
	return &CredentialKeyServiceServer{
		service: service,
		provisioning: provisioning,
		lifecycle: lifecycle,
	}, nil
}

func (s *CredentialKeyServiceServer) WrapProvisioningCredentialDEK(ctx context.Context, req *cryptographypb.WrapProvisioningCredentialDEKRequest) (*cryptographypb.WrapProvisioningCredentialDEKResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "credential provisioning request is invalid")
	}
	if s == nil || s.provisioning == nil {
		return nil, status.Error(codes.Unavailable, "credential provisioning service is unavailable")
	}
	principal, ok := PrincipalFromContext(ctx)
	if !ok || !validTransportPrincipal(principal) {
		return nil, status.Error(codes.Unauthenticated, "Host workload authentication failed")
	}
	purpose, err := mapPurpose(req.GetPurpose())
	if err != nil { return nil, err }
	suite, err := mapCipherSuite(req.GetCipherSuite())
	if err != nil { return nil, err }
	if len(req.GetDek()) != 32 || req.GetProvisioningHandle() == "" || req.GetOperationId() == "" {
		return nil, status.Error(codes.InvalidArgument, "credential provisioning request is invalid")
	}
	dek := append([]byte(nil), req.GetDek()...)
	defer clear(dek)
	result, err := s.provisioning.WrapForProvisioning(ctx, credentialkeys.ProvisioningWrapRequest{
		Principal: principal,
		Purpose: purpose,
		CredentialRef: req.GetCredentialRef(),
		EnvelopeVersion: req.GetEnvelopeVersion(),
		CipherSuite: suite,
		ProvisioningHandle: req.GetProvisioningHandle(),
		OperationID: req.GetOperationId(),
		DEK: dek,
	})
	if err != nil { return nil, mapCredentialKeyError(err) }
	return &cryptographypb.WrapProvisioningCredentialDEKResponse{
		KeyId: result.KeyID,
		WrappingNonce: append([]byte(nil), result.Nonce...),
		WrappedDek: append([]byte(nil), result.WrappedDEK...),
	}, nil
}

func (s *CredentialKeyServiceServer) WrapCredentialDEK(ctx context.Context, req *cryptographypb.WrapCredentialDEKRequest) (*cryptographypb.WrapCredentialDEKResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "credential key request is invalid")
	}
	principal, ok := PrincipalFromContext(ctx)
	if !ok || !validTransportPrincipal(principal) {
		return nil, status.Error(codes.Unauthenticated, "Host workload authentication failed")
	}
	purpose, err := mapPurpose(req.GetPurpose())
	if err != nil { return nil, err }
	suite, err := mapCipherSuite(req.GetCipherSuite())
	if err != nil { return nil, err }

	if len(req.GetDek()) != 32 {
		return nil, status.Error(codes.InvalidArgument, "credential key request is invalid")
	}
	dek := append([]byte(nil), req.GetDek()...)
	defer clear(dek)
	result, err := s.service.Wrap(ctx, credentialkeys.WrapRequest{
		Principal: principal, Purpose: purpose, CredentialRef: req.GetCredentialRef(),
		EnvelopeVersion: req.GetEnvelopeVersion(), CipherSuite: suite, DEK: dek,
	})
	if err != nil { return nil, mapCredentialKeyError(err) }
	return &cryptographypb.WrapCredentialDEKResponse{
		KeyId: result.KeyID, WrappingNonce: append([]byte(nil), result.Nonce...),
		WrappedDek: append([]byte(nil), result.WrappedDEK...),
	}, nil
}

func (s *CredentialKeyServiceServer) UnwrapCredentialDEK(ctx context.Context, req *cryptographypb.UnwrapCredentialDEKRequest) (*cryptographypb.UnwrapCredentialDEKResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "credential key request is invalid")
	}
	principal, ok := PrincipalFromContext(ctx)
	if !ok || !validTransportPrincipal(principal) {
		return nil, status.Error(codes.Unauthenticated, "Host workload authentication failed")
	}
	purpose, err := mapPurpose(req.GetPurpose())
	if err != nil { return nil, err }
	suite, err := mapCipherSuite(req.GetCipherSuite())
	if err != nil { return nil, err }

	if len(req.GetWrappingNonce()) != 12 || len(req.GetWrappedDek()) != 48 || len(req.GetKeyId()) < 1 || len(req.GetKeyId()) > 255 {
		return nil, status.Error(codes.InvalidArgument, "credential key request is invalid")
	}
	result, err := s.service.Unwrap(ctx, credentialkeys.UnwrapRequest{
		Principal: principal, Purpose: purpose, CredentialRef: req.GetCredentialRef(),
		EnvelopeVersion: req.GetEnvelopeVersion(), CipherSuite: suite, KeyID: req.GetKeyId(),
		Nonce: append([]byte(nil), req.GetWrappingNonce()...), WrappedDEK: append([]byte(nil), req.GetWrappedDek()...),
	})
	if err != nil { return nil, mapCredentialKeyError(err) }
	defer clear(result)
	return &cryptographypb.UnwrapCredentialDEKResponse{Dek: append([]byte(nil), result...)}, nil
}

func validTransportPrincipal(p credentialkeys.Principal) bool {
	return p.RegistrationID != "" && p.InstallationID != "" && p.WorkloadID != ""
}

func mapPurpose(value cryptographypb.CredentialKeyPurpose) (uint32, error) {
	switch value {
	case cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE:
		return credentialkeys.PurposeAICredentialStorage, nil
	default:
		return 0, status.Error(codes.InvalidArgument, "credential key purpose is invalid")
	}
}

func mapCipherSuite(value cryptographypb.CredentialEnvelopeCipherSuite) (uint32, error) {
	switch value {
	case cryptographypb.CredentialEnvelopeCipherSuite_CREDENTIAL_ENVELOPE_CIPHER_SUITE_AES_256_GCM:
		return credentialkeys.CipherSuiteAES256GCM, nil
	default:
		return 0, status.Error(codes.InvalidArgument, "credential envelope cipher suite is invalid")
	}
}

func mapCredentialKeyError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, "credential key operation was canceled")
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "credential key operation deadline exceeded")
	case errors.Is(err, credentialkeys.ErrInvalidRequest):
		return status.Error(codes.InvalidArgument, "credential key request is invalid")
	case errors.Is(err, credentialkeys.ErrUnsupportedEnvelope):
		return status.Error(codes.FailedPrecondition, "credential envelope is not supported")
	case errors.Is(err, credentialkeys.ErrNotAuthorized):
		return status.Error(codes.PermissionDenied, "workload is not authorized for this credential")
	case errors.Is(err, credentialledger.ErrProvisioningAttemptNotFound):
		return status.Error(codes.FailedPrecondition, "credential provisioning attempt is unavailable")
	case errors.Is(err, credentialledger.ErrProvisioningAttemptExpired),
		errors.Is(err, credentialledger.ErrProvisioningAttemptInvalidated),
		errors.Is(err, credentialledger.ErrInvalidProvisioningAttempt):
		return status.Error(codes.FailedPrecondition, "credential provisioning attempt is no longer valid")
	case errors.Is(err, credentialledger.ErrNotFound):
		return status.Error(codes.NotFound, "credential ownership record was not found")
	case errors.Is(err, credentialkeys.ErrKeyUnavailable):
		return status.Error(codes.Unavailable, "credential key service is unavailable")
	case errors.Is(err, credentialkeys.ErrAuthenticationFailed):
		return status.Error(codes.DataLoss, "credential envelope authentication failed")
	default:
		return status.Error(codes.Internal, "credential key operation failed")
	}
}
