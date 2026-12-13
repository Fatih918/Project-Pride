//go:build linux

package credential

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"unicode/utf8"

	cryptographypb "pride-ai-module/pride/cryptography/v1"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

var (
	ErrCredentialKeyAuthorization = errors.New("Host rejected credential key authorization")
	ErrCredentialProvisioningRejected = errors.New("Host rejected credential provisioning attempt")
	ErrCredentialKeyClientConfig = errors.New("invalid Host credential key client configuration")
)

type HostKeyProviderConfig struct {
	UnixSocketPath string
}

type credentialKeyRPC interface {
	WrapCredentialDEK(context.Context, *cryptographypb.WrapCredentialDEKRequest, ...grpc.CallOption) (*cryptographypb.WrapCredentialDEKResponse, error)
	UnwrapCredentialDEK(context.Context, *cryptographypb.UnwrapCredentialDEKRequest, ...grpc.CallOption) (*cryptographypb.UnwrapCredentialDEKResponse, error)
	WrapProvisioningCredentialDEK(context.Context, *cryptographypb.WrapProvisioningCredentialDEKRequest, ...grpc.CallOption) (*cryptographypb.WrapProvisioningCredentialDEKResponse, error)
}

// HostKeyProvider is the AI Module's client for the Host-owned local key
// service. It never receives or stores raw KEK material.
type HostKeyProvider struct {
	conn *grpc.ClientConn
	client credentialKeyRPC
}

var _ EnvelopeKeyProvider = (*HostKeyProvider)(nil)
var _ ProvisioningEnvelopeKeyProvider = (*HostKeyProvider)(nil)

func NewHostKeyProvider(ctx context.Context, cfg HostKeyProviderConfig) (*HostKeyProvider, error) {
	if ctx == nil || ctx.Err() != nil {
		if ctx == nil { return nil, fmt.Errorf("%w: context is nil", ErrCredentialKeyClientConfig) }
		return nil, ctx.Err()
	}
	if err := validateHostKeyProviderConfig(cfg); err != nil { return nil, err }

	dialer := func(ctx context.Context, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", cfg.UnixSocketPath)
	}
	conn, err := grpc.DialContext(
		ctx,
		"passthrough:///pride-host-credential-key",
		grpc.WithContextDialer(dialer),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithBlock(),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(16<<10), grpc.MaxCallSendMsgSize(16<<10)),
	)
	if err != nil {
		if ctx.Err() != nil { return nil, ctx.Err() }
		return nil, fmt.Errorf("%w: connect to Host credential key service", ErrCredentialKeyUnavailable)
	}
	client := cryptographypb.NewCredentialKeyServiceClient(conn)
	return &HostKeyProvider{conn: conn, client: client}, nil
}

func validateHostKeyProviderConfig(cfg HostKeyProviderConfig) error {
	path := cfg.UnixSocketPath
	if path == "" || !strings.HasPrefix(path, "/") || strings.TrimSpace(path) != path ||
		!utf8.ValidString(path) || len([]byte(path)) > 107 || strings.ContainsRune(path, 0) {
		return fmt.Errorf("%w: Unix socket path must be an absolute Linux socket path of at most 107 bytes", ErrCredentialKeyClientConfig)
	}
	return nil
}

func (p *HostKeyProvider) Close() error {
	if p == nil || p.conn == nil { return nil }
	return p.conn.Close()
}

func (p *HostKeyProvider) WrapDEK(ctx context.Context, credentialRef string, dek []byte) (WrappedCredentialDEK, error) {
	if p == nil || p.client == nil { return WrappedCredentialDEK{}, ErrCredentialKeyUnavailable }
	if ctx == nil { return WrappedCredentialDEK{}, ErrCredentialKeyClientConfig }
	if err := ctx.Err(); err != nil { return WrappedCredentialDEK{}, err }
	if len(dek) != credentialEnvelopeV1DEKSize { return WrappedCredentialDEK{}, ErrInvalidCredentialEnvelope }

	transient := append([]byte(nil), dek...)
	defer clear(transient)
	response, err := p.client.WrapCredentialDEK(ctx, &cryptographypb.WrapCredentialDEKRequest{
		RequestId: uuid.NewString(),
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: credentialRef,
		EnvelopeVersion: uint32(credentialEnvelopeV1Version),
		CipherSuite: cryptographypb.CredentialEnvelopeCipherSuite_CREDENTIAL_ENVELOPE_CIPHER_SUITE_AES_256_GCM,
		Dek: transient,
	})
	if err != nil { return WrappedCredentialDEK{}, mapHostCredentialKeyError(err, false, false) }
	if response == nil { return WrappedCredentialDEK{}, ErrCredentialKeyUnavailable }
	return WrappedCredentialDEK{
		KeyID: response.GetKeyId(),
		Nonce: append([]byte(nil), response.GetWrappingNonce()...),
		Ciphertext: append([]byte(nil), response.GetWrappedDek()...),
	}, nil
}

func (p *HostKeyProvider) UnwrapDEK(ctx context.Context, credentialRef, keyID string, nonce, wrapped []byte) ([]byte, error) {
	if p == nil || p.client == nil { return nil, ErrCredentialKeyUnavailable }
	if ctx == nil { return nil, ErrCredentialKeyClientConfig }
	if err := ctx.Err(); err != nil { return nil, err }
	response, err := p.client.UnwrapCredentialDEK(ctx, &cryptographypb.UnwrapCredentialDEKRequest{
		RequestId: uuid.NewString(),
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: credentialRef,
		EnvelopeVersion: uint32(credentialEnvelopeV1Version),
		CipherSuite: cryptographypb.CredentialEnvelopeCipherSuite_CREDENTIAL_ENVELOPE_CIPHER_SUITE_AES_256_GCM,
		KeyId: keyID,
		WrappingNonce: append([]byte(nil), nonce...),
		WrappedDek: append([]byte(nil), wrapped...),
	})
	if err != nil { return nil, mapHostCredentialKeyError(err, true, false) }
	if response == nil { return nil, ErrCredentialKeyUnavailable }
	dek := append([]byte(nil), response.GetDek()...)
	clear(response.Dek)
	if len(dek) != credentialEnvelopeV1DEKSize {
		clear(dek)
		return nil, ErrInvalidCredentialEnvelope
	}
	return dek, nil
}

// WrapProvisioningDEK is intentionally separate from normal WrapDEK. The
// Host accepts it only for the exact pending attempt identified by the
// one-time handle and caller-stable operation ID.
func (p *HostKeyProvider) WrapProvisioningDEK(ctx context.Context, credentialRef string, dek []byte, handle, operationID string) (WrappedCredentialDEK, error) {
	if p == nil || p.client == nil { return WrappedCredentialDEK{}, ErrCredentialKeyUnavailable }
	if ctx == nil { return WrappedCredentialDEK{}, ErrCredentialKeyClientConfig }
	if err := ctx.Err(); err != nil { return WrappedCredentialDEK{}, err }
	if len(dek) != credentialEnvelopeV1DEKSize || handle == "" || operationID == "" {
		return WrappedCredentialDEK{}, ErrInvalidCredentialEnvelope
	}
	transient := append([]byte(nil), dek...)
	defer clear(transient)
	response, err := p.client.WrapProvisioningCredentialDEK(ctx, &cryptographypb.WrapProvisioningCredentialDEKRequest{
		OperationId: operationID,
		ProvisioningHandle: handle,
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: credentialRef,
		EnvelopeVersion: uint32(credentialEnvelopeV1Version),
		CipherSuite: cryptographypb.CredentialEnvelopeCipherSuite_CREDENTIAL_ENVELOPE_CIPHER_SUITE_AES_256_GCM,
		Dek: transient,
	})
	if err != nil { return WrappedCredentialDEK{}, mapHostCredentialKeyError(err, false, true) }
	if response == nil { return WrappedCredentialDEK{}, ErrCredentialKeyUnavailable }
	return WrappedCredentialDEK{
		KeyID: response.GetKeyId(),
		Nonce: append([]byte(nil), response.GetWrappingNonce()...),
		Ciphertext: append([]byte(nil), response.GetWrappedDek()...),
	}, nil
}

func mapHostCredentialKeyError(err error, unwrapping, provisioning bool) error {
	switch status.Code(err) {
	case codes.Canceled:
		return context.Canceled
	case codes.DeadlineExceeded:
		return context.DeadlineExceeded
	case codes.InvalidArgument:
		return ErrInvalidCredentialEnvelope
	case codes.Unauthenticated:
		return ErrCredentialKeyAuthorization
	case codes.PermissionDenied:
		return ErrCredentialKeyAuthorization
	case codes.DataLoss:
		if unwrapping { return ErrCredentialKeyAuthentication }
		return ErrCredentialKeyUnavailable
	case codes.FailedPrecondition:
		if provisioning { return ErrCredentialProvisioningRejected }
		return ErrUnsupportedCredentialEnvelope
	case codes.Unavailable, codes.ResourceExhausted:
		return ErrCredentialKeyUnavailable
	default:
		return fmt.Errorf("%w: Host credential key RPC failed", ErrCredentialKeyUnavailable)
	}
}
