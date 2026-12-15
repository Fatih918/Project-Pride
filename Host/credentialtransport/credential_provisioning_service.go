package credentialtransport

import (
	"context"
	"errors"
	"time"

	"pride-host/credentiallifecycle"
	"pride-host/credentialledger"
	cryptographypb "pride-host/credentialtransport/gen/pride/cryptography/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// BeginCredentialProvisioning creates a pending ownership record and returns
// the Host-generated reference and one-time handle to the authenticated
// workload. Installation/workload identifiers are never accepted from RPC
// fields; they are derived from the authenticated Unix peer principal.
func (s *CredentialKeyServiceServer) BeginCredentialProvisioning(
	ctx context.Context,
	req *cryptographypb.BeginCredentialProvisioningRequest,
) (*cryptographypb.BeginCredentialProvisioningResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "credential provisioning request is invalid")
	}
	if s == nil || s.lifecycle == nil {
		return nil, status.Error(codes.Unavailable, "credential provisioning service is unavailable")
	}
	principal, ok := PrincipalFromContext(ctx)
	if !ok || !validTransportPrincipal(principal) {
		return nil, status.Error(codes.Unauthenticated, "Host workload authentication failed")
	}
	purpose, err := mapPurpose(req.GetPurpose())
	if err != nil {
		return nil, err
	}
	if req.GetTtlSeconds() == 0 || req.GetRequestId() == "" || len(req.GetRequestId()) > 128 {
		return nil, status.Error(codes.InvalidArgument, "credential provisioning TTL is invalid")
	}

	session, err := s.lifecycle.BeginCredentialProvisioningIdempotent(
		ctx,
		principal.InstallationID,
		principal.WorkloadID,
		purpose,
		time.Duration(req.GetTtlSeconds())*time.Second,
		req.GetRequestId(),
	)
	if err != nil {
		return nil, mapCredentialProvisioningError(err)
	}
	state:=cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_UNSPECIFIED
	switch session.State {
	case credentialledger.StatePending:
		state=cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_PENDING
	case credentialledger.StateActive:
		state=cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_ACTIVE
	case credentialledger.StateRevoking:
		state=cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_REVOKING
	case credentialledger.StateRevoked:
		state=cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_REVOKED
	}
	return &cryptographypb.BeginCredentialProvisioningResponse{
		CredentialRef: session.Key.CredentialRef,
		ProvisioningHandle: session.Handle,
		ExpiresAtUnixMs: session.ExpiresAt.UnixMilli(),
		State: state,
	}, nil
}

// ActivateCredentialProvisioning delegates activation to Host. The
// coordinator verifies the exact durable Module payload before publishing
// authorization, so a caller cannot activate an absent payload.
func (s *CredentialKeyServiceServer) ActivateCredentialProvisioning(
	ctx context.Context,
	req *cryptographypb.ActivateCredentialProvisioningRequest,
) (*cryptographypb.ActivateCredentialProvisioningResponse, error) {
	if req == nil || req.GetCredentialRef() == "" || req.GetProvisioningHandle() == "" {
		return nil, status.Error(codes.InvalidArgument, "credential provisioning request is invalid")
	}
	if s == nil || s.lifecycle == nil {
		return nil, status.Error(codes.Unavailable, "credential provisioning service is unavailable")
	}
	principal, ok := PrincipalFromContext(ctx)
	if !ok || !validTransportPrincipal(principal) {
		return nil, status.Error(codes.Unauthenticated, "Host workload authentication failed")
	}
	purpose, err := mapPurpose(req.GetPurpose())
	if err != nil {
		return nil, err
	}
	key := credentialledger.Key{
		InstallationID: principal.InstallationID,
		WorkloadID: principal.WorkloadID,
		Purpose: purpose,
		CredentialRef: req.GetCredentialRef(),
	}
	if err := s.lifecycle.Activate(ctx, key, req.GetProvisioningHandle()); err != nil {
		return nil, mapCredentialProvisioningError(err)
	}
	return &cryptographypb.ActivateCredentialProvisioningResponse{}, nil
}

func mapCredentialProvisioningError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, "credential provisioning was canceled")
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "credential provisioning deadline exceeded")
	case errors.Is(err, credentiallifecycle.ErrInvalidRequest),
		errors.Is(err, credentiallifecycle.ErrInvalidProvisioningTTL):
		return status.Error(codes.InvalidArgument, "credential provisioning request is invalid")
	case errors.Is(err, credentialledger.ErrProvisioningIdempotencyConflict):
		return status.Error(codes.InvalidArgument, "credential provisioning request ID was reused with different parameters or a completed attempt")
	case errors.Is(err, credentiallifecycle.ErrCredentialReferenceGeneration):
		return status.Error(codes.Unavailable, "credential reference generation is unavailable")
	case errors.Is(err, credentiallifecycle.ErrPayloadUnverified):
		return status.Error(codes.FailedPrecondition, "credential payload verification failed")
	case errors.Is(err, credentialledger.ErrNotFound):
		return status.Error(codes.NotFound, "credential ownership record was not found")
	case errors.Is(err, credentialledger.ErrInvalidProvisioningAttempt),
		errors.Is(err, credentialledger.ErrProvisioningAttemptNotFound),
		errors.Is(err, credentialledger.ErrProvisioningAttemptExpired),
		errors.Is(err, credentialledger.ErrProvisioningAttemptInvalidated),
		errors.Is(err, credentialledger.ErrInvalidTransition):
		return status.Error(codes.FailedPrecondition, "credential provisioning attempt is no longer valid")
	default:
		return status.Error(codes.Internal, "credential provisioning operation failed")
	}
}



// GetCredentialProvisioningStatus reads lifecycle state only for the exact
// credential tuple belonging to the authenticated workload. Identity is
// derived exclusively from the local IPC principal.
func (s *CredentialKeyServiceServer) GetCredentialProvisioningStatus(
	ctx context.Context,
	req *cryptographypb.GetCredentialProvisioningStatusRequest,
) (*cryptographypb.GetCredentialProvisioningStatusResponse, error) {
	if req == nil || req.GetCredentialRef() == "" {
		return nil, status.Error(codes.InvalidArgument, "credential status request is invalid")
	}
	if s == nil || s.lifecycle == nil {
		return nil, status.Error(codes.Unavailable, "credential lifecycle service is unavailable")
	}
	principal, ok := PrincipalFromContext(ctx)
	if !ok || !validTransportPrincipal(principal) {
		return nil, status.Error(codes.Unauthenticated, "Host workload authentication failed")
	}
	purpose, err := mapPurpose(req.GetPurpose())
	if err != nil {
		return nil, err
	}
	key := credentialledger.Key{
		InstallationID: principal.InstallationID,
		WorkloadID: principal.WorkloadID,
		Purpose: purpose,
		CredentialRef: req.GetCredentialRef(),
	}
	state, err := s.lifecycle.ProvisioningStatus(ctx, key)
	if err != nil {
		return nil, mapCredentialProvisioningError(err)
	}
	response := &cryptographypb.GetCredentialProvisioningStatusResponse{}
	switch state {
	case credentialledger.StatePending:
		response.State = cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_PENDING
	case credentialledger.StateActive:
		response.State = cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_ACTIVE
	case credentialledger.StateRevoking:
		response.State = cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_REVOKING
	case credentialledger.StateRevoked:
		response.State = cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_REVOKED
	default:
		return nil, status.Error(codes.Internal, "credential lifecycle state is invalid")
	}
	return response, nil
}

// RevokeCredential revokes only the credential tuple belonging to the
// authenticated workload. Installation and workload identity are derived
// exclusively from the authenticated local IPC principal.
func (s *CredentialKeyServiceServer) RevokeCredential(
	ctx context.Context,
	req *cryptographypb.RevokeCredentialRequest,
) (*cryptographypb.RevokeCredentialResponse, error) {
	if req == nil || req.GetCredentialRef() == "" {
		return nil, status.Error(codes.InvalidArgument, "credential revocation request is invalid")
	}
	if s == nil || s.lifecycle == nil {
		return nil, status.Error(codes.Unavailable, "credential lifecycle service is unavailable")
	}
	principal, ok := PrincipalFromContext(ctx)
	if !ok || !validTransportPrincipal(principal) {
		return nil, status.Error(codes.Unauthenticated, "Host workload authentication failed")
	}
	purpose, err := mapPurpose(req.GetPurpose())
	if err != nil {
		return nil, err
	}
	key := credentialledger.Key{
		InstallationID: principal.InstallationID,
		WorkloadID: principal.WorkloadID,
		Purpose: purpose,
		CredentialRef: req.GetCredentialRef(),
	}
	if err := s.lifecycle.Revoke(ctx, key); err != nil {
		return nil, mapCredentialProvisioningError(err)
	}
	return &cryptographypb.RevokeCredentialResponse{}, nil
}
