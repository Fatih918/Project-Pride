package credentiallifecycle

import (
	"context"
	"errors"
	"fmt"

	"pride-ai-module/credential"
)

var (
	ErrInvalidRequest = errors.New("invalid credential lifecycle request")
	ErrInvalidService = errors.New("credential lifecycle service is unavailable")
)

// PayloadService exposes only the narrow operations required by the Host
// ownership coordinator. The AI Module remains the payload data owner.
type PayloadService struct {
	credentials *credential.Service
}

func NewPayloadService(credentials *credential.Service) (*PayloadService, error) {
	if credentials == nil {
		return nil, ErrInvalidService
	}
	return &PayloadService{credentials: credentials}, nil
}

// DeleteCredential removes a payload if present. Configuration references
// remain authoritative: credential.ErrInUse is never treated as success.
func (s *PayloadService) DeleteCredential(ctx context.Context, ref string) error {
	if ctx == nil {
		return fmt.Errorf("%w: context is nil", ErrInvalidRequest)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.credentials == nil {
		return ErrInvalidService
	}
	if ref == "" {
		return fmt.Errorf("%w: credential reference is empty", ErrInvalidRequest)
	}
	return s.credentials.DeleteIdempotent(ctx, ref)
}

// VerifyCredential confirms durable presence and structural Envelope v1
// validity without decrypting the payload or requesting Host DEK unwrap.
func (s *PayloadService) VerifyCredential(ctx context.Context, ref string) error {
	if ctx == nil {
		return fmt.Errorf("%w: context is nil", ErrInvalidRequest)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.credentials == nil {
		return ErrInvalidService
	}
	if ref == "" {
		return fmt.Errorf("%w: credential reference is empty", ErrInvalidRequest)
	}
	return s.credentials.VerifyPayload(ctx, ref)
}
