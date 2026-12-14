package credential

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

var ErrPayloadVerificationUnavailable = errors.New("credential payload verification unavailable")

type Service struct {
	store Store
}

func NewService(store Store) *Service {
	return &Service{
		store: store,
	}
}

func (s *Service) Create(
	ctx context.Context,
	secret []byte,
) (string, error) {
	if len(secret) == 0 {
		return "", fmt.Errorf("credential secret must not be empty")
	}

	ref := "cred_" + uuid.NewString()

	err := s.store.Set(
		ctx,
		Credential{
			Ref:   ref,
			Value: secret,
		},
	)
	if err != nil {
		return "", fmt.Errorf("store credential: %w", err)
	}

	return ref, nil
}

func (s *Service) Get(
	ctx context.Context,
	ref string,
) (Credential, error) {
	if ref == "" {
		return Credential{}, fmt.Errorf("credential reference must not be empty")
	}

	credential, err := s.store.Get(ctx, ref)
	if err != nil {
		return Credential{}, fmt.Errorf("get credential: %w", err)
	}

	return credential, nil
}

func (s *Service) Update(
	ctx context.Context,
	ref string,
	secret []byte,
) error {
	if ref == "" {
		return fmt.Errorf("credential reference must not be empty")
	}

	if len(secret) == 0 {
		return fmt.Errorf("credential secret must not be empty")
	}

	if _, err := s.store.Get(ctx, ref); err != nil {
		return fmt.Errorf("get existing credential: %w", err)
	}

	if err := s.store.Set(ctx, Credential{
		Ref:   ref,
		Value: secret,
	}); err != nil {
		return fmt.Errorf("update credential: %w", err)
	}

	return nil
}

func (s *Service) Delete(
	ctx context.Context,
	ref string,
) error {
	if ref == "" {
		return fmt.Errorf("credential reference must not be empty")
	}
	if s == nil || s.store == nil {
		return fmt.Errorf("credential service store must not be nil")
	}

	if err := s.store.Delete(ctx, ref); err != nil {
		return fmt.Errorf("delete credential: %w", err)
	}

	return nil
}

// DeleteIdempotent removes a credential payload if it exists. It is intended
// for trusted lifecycle recovery paths that may retry after an uncertain
// result (for example, a process crash after deletion but before the Host
// ownership ledger records completion). Reference-in-use and storage errors
// remain failures; only ErrNotFound is treated as successful completion.
func (s *Service) DeleteIdempotent(
	ctx context.Context,
	ref string,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if ref == "" {
		return fmt.Errorf("credential reference must not be empty")
	}
	if s == nil || s.store == nil {
		return fmt.Errorf("credential service store must not be nil")
	}

	if err := s.store.Delete(ctx, ref); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return fmt.Errorf("delete credential idempotently: %w", err)
	}
	return nil
}

// VerifyPayload proves that an exact encrypted payload is durably stored and
// structurally parseable without decrypting it. The underlying encrypted store
// must explicitly implement this pre-activation verification contract.
func (s *Service) VerifyPayload(ctx context.Context, ref string) error {
	if ctx == nil {
		return fmt.Errorf("context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if ref == "" || s == nil || s.store == nil {
		return fmt.Errorf("credential payload verification request is invalid")
	}
	verifier, ok := s.store.(interface {
		VerifyPayload(context.Context, string) error
	})
	if !ok {
		return ErrPayloadVerificationUnavailable
	}
	return verifier.VerifyPayload(ctx, ref)
}
