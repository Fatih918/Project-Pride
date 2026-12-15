//go:build !linux

package credential

import (
	"context"
	"errors"
	"time"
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

// The initial Host peer-authenticated credential key transport is Linux-only.
// Other platforms require their own native local IPC and peer-authentication
// implementation; they must not silently fall back to TCP.
type HostKeyProvider struct{}

func NewHostKeyProvider(context.Context, HostKeyProviderConfig) (*HostKeyProvider, error) {
	return nil, ErrCredentialKeyClientConfig
}
func (*HostKeyProvider) Close() error { return nil }
func (*HostKeyProvider) BeginCredentialProvisioning(context.Context, time.Duration, string) (CredentialProvisioningSession, error) {
	return CredentialProvisioningSession{}, ErrCredentialKeyUnavailable
}
func (*HostKeyProvider) ActivateCredentialProvisioning(context.Context, string, string) error {
	return ErrCredentialKeyUnavailable
}
func (*HostKeyProvider) WrapDEK(context.Context, string, []byte) (WrappedCredentialDEK, error) {
	return WrappedCredentialDEK{}, ErrCredentialKeyUnavailable
}
func (*HostKeyProvider) UnwrapDEK(context.Context, string, string, []byte, []byte) ([]byte, error) {
	return nil, ErrCredentialKeyUnavailable
}
func (*HostKeyProvider) WrapProvisioningDEK(context.Context, string, []byte, string, string) (WrappedCredentialDEK, error) {
	return WrappedCredentialDEK{}, ErrCredentialKeyUnavailable
}


// GetCredentialProvisioningStatus remains unavailable off Linux until a
// native authenticated local IPC transport is implemented.
func (*HostKeyProvider) GetCredentialProvisioningStatus(context.Context,string)(CredentialProvisioningState,error){
	return "",ErrCredentialKeyUnavailable
}

// RevokeCredential remains unavailable off Linux until a native authenticated
// local IPC transport is implemented; it never falls back to TCP.
func (*HostKeyProvider) RevokeCredential(context.Context, string) error {
	return ErrCredentialKeyUnavailable
}
