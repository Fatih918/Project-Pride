package credential

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
)

var (
	ErrCredentialProvisioningUnavailable = errors.New("Host credential provisioning is unavailable")
	ErrInvalidCredentialProvisioningSession = errors.New("Host returned an invalid credential provisioning session")
)

const DefaultCredentialProvisioningTTL = 10 * time.Minute

type CredentialProvisioningSession struct {
	CredentialRef string
	Handle        string
	ExpiresAt     time.Time
}

// CredentialProvisioner is the narrow AI Module client contract for Host
// reference issuance and activation. It does not expose Host ledger authority.
type CredentialProvisioner interface {
	BeginCredentialProvisioning(ctx context.Context, ttl time.Duration) (CredentialProvisioningSession, error)
	ActivateCredentialProvisioning(ctx context.Context, credentialRef, handle string) error
	RevokeCredential(ctx context.Context, credentialRef string) error
}

type ProvisioningPayloadWriter interface {
	CreateForProvisioning(ctx context.Context, ref string, secret, dek []byte, handle, operationID string) error
}

// CredentialProvisioningService coordinates one bounded provisioning attempt.
// The Host owns reference issuance and activation; the Module owns encryption
// and durable ciphertext storage.
type CredentialProvisioningService struct {
	host   CredentialProvisioner
	store  ProvisioningPayloadWriter
	ttl    time.Duration
	random io.Reader
}

func NewCredentialProvisioningService(
	host CredentialProvisioner,
	store ProvisioningPayloadWriter,
	ttl time.Duration,
) (*CredentialProvisioningService, error) {
	if host == nil || store == nil || ttl <= 0 || ttl > DefaultCredentialProvisioningTTL || ttl%time.Second != 0 {
		return nil, ErrCredentialProvisioningUnavailable
	}
	return &CredentialProvisioningService{host: host, store: store, ttl: ttl, random: rand.Reader}, nil
}

func (s *CredentialProvisioningService) Create(ctx context.Context, secret []byte) (string, error) {
	if ctx == nil {
		return "", fmt.Errorf("%w: context must not be nil", ErrInvalidCredentialEnvelope)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s == nil || s.host == nil || s.store == nil || len(secret) == 0 {
		return "", ErrCredentialProvisioningUnavailable
	}

	session, err := s.host.BeginCredentialProvisioning(ctx, s.ttl)
	if err != nil {
		return "", fmt.Errorf("begin Host credential provisioning: %w", err)
	}
	if session.CredentialRef == "" || session.Handle == "" || !session.ExpiresAt.After(time.Now()) {
		// If Host returned a reference but an unusable session, preserve the
		// reference so the configuration boundary can request owner-scoped
		// revocation instead of silently abandoning the pending record.
		return session.CredentialRef, ErrInvalidCredentialProvisioningSession
	}

	dek := make([]byte, credentialEnvelopeV1DEKSize)
	defer clear(dek)
	if _, err := io.ReadFull(s.random, dek); err != nil {
		return session.CredentialRef, fmt.Errorf("generate transient credential DEK: %w", err)
	}
	operationID := uuid.NewString()

	if err := s.store.CreateForProvisioning(ctx, session.CredentialRef, secret, dek, session.Handle, operationID); err != nil {
		return session.CredentialRef, fmt.Errorf("store Host-provisioned credential payload: %w", err)
	}
	if err := s.host.ActivateCredentialProvisioning(ctx, session.CredentialRef, session.Handle); err != nil {
		// The Host may have committed activation before a transport failure.
		// Active-state activation is idempotent, so make one bounded retry
		// while the caller context remains usable.
		if ctx.Err() == nil {
			retryErr := s.host.ActivateCredentialProvisioning(ctx, session.CredentialRef, session.Handle)
			if retryErr == nil {
				return session.CredentialRef, nil
			}
			return session.CredentialRef, fmt.Errorf("activate Host credential ownership (initial and retry failed): %w", errors.Join(err, retryErr))
		}
		return session.CredentialRef, fmt.Errorf("activate Host credential ownership: %w", err)
	}
	return session.CredentialRef, nil
}


// RevokeCredential delegates cleanup to Host. The Host derives workload
// ownership from the authenticated transport peer and performs the durable
// authorization-withdrawal-before-payload-deletion lifecycle.
func (s *CredentialProvisioningService) RevokeCredential(ctx context.Context, credentialRef string) error {
	if ctx == nil {
		return ErrInvalidCredentialProvisioningSession
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.host == nil {
		return ErrCredentialProvisioningUnavailable
	}
	if err := validateCredentialRef(credentialRef); err != nil {
		return ErrInvalidCredentialProvisioningSession
	}
	return s.host.RevokeCredential(ctx, credentialRef)
}
