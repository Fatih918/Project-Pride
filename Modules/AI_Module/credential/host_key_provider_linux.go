//go:build linux

package credential

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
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
	ErrCredentialKeyPeerAuthentication = errors.New("Host credential key server peer authentication failed")
)

type HostKeyProviderConfig struct {
	UnixSocketPath string
	ExpectedHostUID *uint32
	ExpectedHostGID *uint32
}

type credentialKeyRPC interface {
	BeginCredentialProvisioning(context.Context, *cryptographypb.BeginCredentialProvisioningRequest, ...grpc.CallOption) (*cryptographypb.BeginCredentialProvisioningResponse, error)
	ActivateCredentialProvisioning(context.Context, *cryptographypb.ActivateCredentialProvisioningRequest, ...grpc.CallOption) (*cryptographypb.ActivateCredentialProvisioningResponse, error)
	RevokeCredential(context.Context, *cryptographypb.RevokeCredentialRequest, ...grpc.CallOption) (*cryptographypb.RevokeCredentialResponse, error)
	GetCredentialProvisioningStatus(context.Context, *cryptographypb.GetCredentialProvisioningStatusRequest, ...grpc.CallOption) (*cryptographypb.GetCredentialProvisioningStatusResponse, error)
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

	var peerAuthFailed atomic.Bool
	dialer := func(ctx context.Context, _ string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", cfg.UnixSocketPath)
		if err != nil { return nil, err }
		if err := verifyHostPeerCredentials(conn, cfg); err != nil {
			peerAuthFailed.Store(true)
			_ = conn.Close()
			return nil, err
		}
		return conn, nil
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
		if peerAuthFailed.Load() { return nil, ErrCredentialKeyPeerAuthentication }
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
	if cfg.ExpectedHostUID == nil || cfg.ExpectedHostGID == nil {
		return fmt.Errorf("%w: expected Host UID and GID are required for SO_PEERCRED verification", ErrCredentialKeyClientConfig)
	}
	return nil
}

func verifyHostPeerCredentials(conn net.Conn, cfg HostKeyProviderConfig) error {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok { return ErrCredentialKeyPeerAuthentication }
	raw, err := unixConn.SyscallConn()
	if err != nil { return fmt.Errorf("%w: access Unix socket descriptor", ErrCredentialKeyPeerAuthentication) }
	var peer *syscall.Ucred
	var socketErr error
	if err := raw.Control(func(fd uintptr) {
		peer, socketErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil { return fmt.Errorf("%w: inspect connected Host peer", ErrCredentialKeyPeerAuthentication) }
	if socketErr != nil || peer == nil || peer.Uid != *cfg.ExpectedHostUID || peer.Gid != *cfg.ExpectedHostGID {
		return ErrCredentialKeyPeerAuthentication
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
	if err != nil { return WrappedCredentialDEK{}, mapHostCredentialKeyError(err, false) }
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
	if err != nil { return nil, mapHostCredentialKeyError(err, false) }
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
	if err != nil { return WrappedCredentialDEK{}, mapHostCredentialKeyError(err, true) }
	if response == nil { return WrappedCredentialDEK{}, ErrCredentialKeyUnavailable }
	return WrappedCredentialDEK{
		KeyID: response.GetKeyId(),
		Nonce: append([]byte(nil), response.GetWrappingNonce()...),
		Ciphertext: append([]byte(nil), response.GetWrappedDek()...),
	}, nil
}

// BeginCredentialProvisioning asks Host to create the pending ownership
// record and issue the canonical credential reference and one-time handle.
func (p *HostKeyProvider) BeginCredentialProvisioning(ctx context.Context, ttl time.Duration, requestID string) (CredentialProvisioningSession, error) {
	if p == nil || p.client == nil {
		return CredentialProvisioningSession{}, ErrCredentialKeyUnavailable
	}
	if ctx == nil {
		return CredentialProvisioningSession{}, ErrCredentialKeyClientConfig
	}
	if err := ctx.Err(); err != nil {
		return CredentialProvisioningSession{}, err
	}
	if ttl < time.Second || ttl > DefaultCredentialProvisioningTTL || ttl%time.Second != 0 || requestID == "" {
		return CredentialProvisioningSession{}, ErrInvalidCredentialProvisioningSession
	}
	response, err := p.client.BeginCredentialProvisioning(ctx, &cryptographypb.BeginCredentialProvisioningRequest{
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		TtlSeconds: uint32(ttl / time.Second),
		RequestId: requestID,
	})
	if err != nil {
		return CredentialProvisioningSession{}, mapHostProvisioningError(err)
	}
	if response == nil {
		return CredentialProvisioningSession{}, ErrInvalidCredentialProvisioningSession
	}
	session := CredentialProvisioningSession{
		CredentialRef: response.GetCredentialRef(),
		Handle: response.GetProvisioningHandle(),
		ExpiresAt: time.UnixMilli(response.GetExpiresAtUnixMs()).UTC(),
	}
	switch response.GetState() {
	case cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_PENDING:
		session.State=CredentialProvisioningPending
	case cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_ACTIVE:
		session.State=CredentialProvisioningActive
	case cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_REVOKING:
		session.State=CredentialProvisioningRevoking
	case cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_REVOKED:
		session.State=CredentialProvisioningRevoked
	default:
		return CredentialProvisioningSession{},ErrInvalidCredentialProvisioningSession
	}
	if session.CredentialRef=="" {return CredentialProvisioningSession{},ErrInvalidCredentialProvisioningSession}
	return session,nil
}

// ActivateCredentialProvisioning asks Host to verify the durable Module
// payload and publish the active ownership grant.
func (p *HostKeyProvider) ActivateCredentialProvisioning(ctx context.Context, credentialRef, handle string) error {
	if p == nil || p.client == nil {
		return ErrCredentialKeyUnavailable
	}
	if ctx == nil {
		return ErrCredentialKeyClientConfig
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateCredentialRef(credentialRef); err != nil || handle == "" {
		return ErrInvalidCredentialProvisioningSession
	}
	_, err := p.client.ActivateCredentialProvisioning(ctx, &cryptographypb.ActivateCredentialProvisioningRequest{
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: credentialRef,
		ProvisioningHandle: handle,
	})
	if err != nil {
		return mapHostProvisioningError(err)
	}
	return nil
}

func mapHostProvisioningError(err error) error {
	switch status.Code(err) {
	case codes.Canceled:
		return context.Canceled
	case codes.DeadlineExceeded:
		return context.DeadlineExceeded
	case codes.InvalidArgument:
		return ErrInvalidCredentialProvisioningSession
	case codes.Unauthenticated, codes.PermissionDenied:
		return ErrCredentialKeyAuthorization
	case codes.NotFound, codes.FailedPrecondition:
		return ErrCredentialProvisioningRejected
	case codes.Unavailable, codes.ResourceExhausted:
		return ErrCredentialKeyUnavailable
	default:
		return fmt.Errorf("%w: Host provisioning RPC failed", ErrCredentialKeyUnavailable)
	}
}

func mapHostCredentialKeyError(err error, provisioning bool) error {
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
		return ErrCredentialKeyAuthentication
	case codes.FailedPrecondition:
		if provisioning { return ErrCredentialProvisioningRejected }
		return ErrUnsupportedCredentialEnvelope
	case codes.Unavailable, codes.ResourceExhausted:
		return ErrCredentialKeyUnavailable
	default:
		return fmt.Errorf("%w: Host credential key RPC failed", ErrCredentialKeyUnavailable)
	}
}


// GetCredentialProvisioningStatus resolves an uncertain activation outcome
// without requiring or persisting the one-time provisioning handle.
func (p *HostKeyProvider) GetCredentialProvisioningStatus(ctx context.Context, ref string) (CredentialProvisioningState,error) {
	if p==nil || p.client==nil{return "",ErrCredentialKeyUnavailable}
	if ctx==nil{return "",ErrCredentialKeyClientConfig}
	if err:=ctx.Err();err!=nil{return "",err}
	if err:=validateCredentialRef(ref);err!=nil{return "",ErrInvalidCredentialProvisioningSession}
	response,err:=p.client.GetCredentialProvisioningStatus(ctx,&cryptographypb.GetCredentialProvisioningStatusRequest{
		Purpose:cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef:ref,
	})
	if err!=nil{return "",mapHostProvisioningError(err)}
	if response==nil{return "",ErrCredentialKeyUnavailable}
	switch response.GetState(){
	case cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_PENDING:
		return CredentialProvisioningPending,nil
	case cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_ACTIVE:
		return CredentialProvisioningActive,nil
	case cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_REVOKING:
		return CredentialProvisioningRevoking,nil
	case cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_REVOKED:
		return CredentialProvisioningRevoked,nil
	default:
		return "",ErrCredentialProvisioningUnavailable
	}
}

// RevokeCredential asks Host to revoke a reference owned by this authenticated
// workload. The Host derives ownership identity from the Unix peer credentials.
func (p *HostKeyProvider) RevokeCredential(ctx context.Context, credentialRef string) error {
	if p == nil || p.client == nil {
		return ErrCredentialKeyUnavailable
	}
	if ctx == nil {
		return ErrCredentialKeyClientConfig
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateCredentialRef(credentialRef); err != nil {
		return ErrInvalidCredentialProvisioningSession
	}
	_, err := p.client.RevokeCredential(ctx, &cryptographypb.RevokeCredentialRequest{
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: credentialRef,
	})
	if err != nil {
		return mapHostProvisioningError(err)
	}
	return nil
}
