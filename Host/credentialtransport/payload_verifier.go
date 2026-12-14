package credentialtransport

import (
	"context"
	"errors"
	"fmt"

	"pride-host/credentialkeys"
	"pride-host/credentialledger"
	credentiallifecyclepb "pride-host/credentialtransport/gen/pride/credentials/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	ErrPayloadNotFound = errors.New("AI Module credential payload not found")
	ErrPayloadVerificationRejected = errors.New("AI Module credential payload verification rejected")
)

type payloadVerificationRPC interface {
	VerifyCredentialPayload(context.Context, *credentiallifecyclepb.VerifyCredentialPayloadRequest, ...grpc.CallOption) (*credentiallifecyclepb.VerifyCredentialPayloadResponse, error)
}

// PayloadVerifier adapts the authenticated Module lifecycle RPC to the Host
// coordinator. It verifies presence and envelope structure without requesting
// decryption or changing the Host authorization ledger.
type PayloadVerifier struct {
	client payloadVerificationRPC
}

func NewPayloadVerifier(client payloadVerificationRPC) (*PayloadVerifier, error) {
	if client == nil {
		return nil, ErrLifecycleClientConfig
	}
	return &PayloadVerifier{client: client}, nil
}

// NewLifecyclePayloadVerifier binds verification to the already authenticated
// mTLS connection owned by LifecycleClient.
func NewLifecyclePayloadVerifier(client *LifecycleClient) (*PayloadVerifier, error) {
	if client == nil || client.client == nil {
		return nil, ErrLifecycleClientConfig
	}
	return NewPayloadVerifier(client.client)
}

func (v *PayloadVerifier) VerifyCredential(ctx context.Context, key credentialledger.Key) error {
	if v == nil || v.client == nil {
		return ErrLifecycleUnavailable
	}
	if ctx == nil {
		return fmt.Errorf("%w: context is nil", ErrLifecycleClientConfig)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validLifecycleIdentifier(key.InstallationID, 256) ||
		!validLifecycleIdentifier(key.WorkloadID, 256) ||
		key.Purpose != credentialkeys.PurposeAICredentialStorage ||
		!validLifecycleCredentialRef(key.CredentialRef) {
		return credentialledger.ErrInvalidRecord
	}
	_, err := v.client.VerifyCredentialPayload(ctx, &credentiallifecyclepb.VerifyCredentialPayloadRequest{
		CredentialRef: key.CredentialRef,
	})
	return mapPayloadVerificationRPCError(ctx, err)
}

func mapPayloadVerificationRPCError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	switch status.Code(err) {
	case codes.Canceled:
		return context.Canceled
	case codes.DeadlineExceeded:
		return context.DeadlineExceeded
	case codes.NotFound:
		return ErrPayloadNotFound
	case codes.FailedPrecondition:
		return ErrPayloadVerificationRejected
	case codes.InvalidArgument:
		return credentialledger.ErrInvalidRecord
	case codes.Unauthenticated, codes.PermissionDenied:
		return ErrLifecycleRemoteAuth
	case codes.Unavailable, codes.ResourceExhausted:
		return ErrLifecycleUnavailable
	default:
		return fmt.Errorf("AI Module credential payload verification failed: %s", status.Code(err))
	}
}
