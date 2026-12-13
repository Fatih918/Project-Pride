//go:build linux

package credential

import (
	"bytes"
	"context"
	"errors"
	"testing"

	cryptographypb "pride-ai-module/pride/cryptography/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeCredentialKeyRPC struct {
	wrapRequest *cryptographypb.WrapCredentialDEKRequest
	unwrapRequest *cryptographypb.UnwrapCredentialDEKRequest
	provisioningRequest *cryptographypb.WrapProvisioningCredentialDEKRequest
	wrapResponse *cryptographypb.WrapCredentialDEKResponse
	unwrapResponse *cryptographypb.UnwrapCredentialDEKResponse
	provisioningResponse *cryptographypb.WrapProvisioningCredentialDEKResponse
	err error
}

func (f *fakeCredentialKeyRPC) WrapCredentialDEK(_ context.Context, req *cryptographypb.WrapCredentialDEKRequest, _ ...grpc.CallOption) (*cryptographypb.WrapCredentialDEKResponse, error) {
	f.wrapRequest = req
	return f.wrapResponse, f.err
}
func (f *fakeCredentialKeyRPC) UnwrapCredentialDEK(_ context.Context, req *cryptographypb.UnwrapCredentialDEKRequest, _ ...grpc.CallOption) (*cryptographypb.UnwrapCredentialDEKResponse, error) {
	f.unwrapRequest = req
	return f.unwrapResponse, f.err
}
func (f *fakeCredentialKeyRPC) WrapProvisioningCredentialDEK(_ context.Context, req *cryptographypb.WrapProvisioningCredentialDEKRequest, _ ...grpc.CallOption) (*cryptographypb.WrapProvisioningCredentialDEKResponse, error) {
	f.provisioningRequest = req
	return f.provisioningResponse, f.err
}

func TestHostKeyProviderWrapDEKUsesCanonicalContract(t *testing.T) {
	dek := bytes.Repeat([]byte{0x33}, 32)
	fake := &fakeCredentialKeyRPC{wrapResponse: &cryptographypb.WrapCredentialDEKResponse{
		KeyId: "host-kek-01", WrappingNonce: bytes.Repeat([]byte{0x11}, 12), WrappedDek: bytes.Repeat([]byte{0x22}, 48),
	}}
	provider := &HostKeyProvider{client: fake}
	got, err := provider.WrapDEK(context.Background(), "cred-123", dek)
	if err != nil { t.Fatal(err) }
	if fake.wrapRequest.GetRequestId() == "" || fake.wrapRequest.GetCredentialRef() != "cred-123" ||
		fake.wrapRequest.GetEnvelopeVersion() != 1 || len(fake.wrapRequest.GetDek()) != 32 {
		t.Fatalf("unexpected Host wrap request: %#v", fake.wrapRequest)
	}
	if got.KeyID != "host-kek-01" || len(got.Nonce) != 12 || len(got.Ciphertext) != 48 {
		t.Fatalf("unexpected wrapped DEK response: %#v", got)
	}
	if &fake.wrapRequest.Dek[0] == &dek[0] { t.Fatal("RPC request reused caller DEK buffer") }
}

func TestHostKeyProviderUnwrapDEKCopiesAndClearsResponse(t *testing.T) {
	original := bytes.Repeat([]byte{0x44}, 32)
	response := &cryptographypb.UnwrapCredentialDEKResponse{Dek: append([]byte(nil), original...)}
	fake := &fakeCredentialKeyRPC{unwrapResponse: response}
	provider := &HostKeyProvider{client: fake}
	got, err := provider.UnwrapDEK(context.Background(), "cred-123", "host-kek-01", bytes.Repeat([]byte{1}, 12), bytes.Repeat([]byte{2}, 48))
	if err != nil { t.Fatal(err) }
	if !bytes.Equal(got, original) { t.Fatal("unwrapped DEK mismatch") }
	if !bytes.Equal(response.GetDek(), make([]byte, 32)) { t.Fatal("RPC response DEK buffer was not cleared") }
	if fake.unwrapRequest.GetCredentialRef() != "cred-123" || fake.unwrapRequest.GetKeyId() != "host-kek-01" {
		t.Fatalf("unexpected Host unwrap request: %#v", fake.unwrapRequest)
	}
}

func TestHostKeyProviderProvisioningWrapRequiresStableAttemptIdentity(t *testing.T) {
	fake := &fakeCredentialKeyRPC{provisioningResponse: &cryptographypb.WrapProvisioningCredentialDEKResponse{
		KeyId: "host-kek-01", WrappingNonce: bytes.Repeat([]byte{3}, 12), WrappedDek: bytes.Repeat([]byte{4}, 48),
	}}
	provider := &HostKeyProvider{client: fake}
	_, err := provider.WrapProvisioningDEK(context.Background(), "cred-pending", bytes.Repeat([]byte{5}, 32), "opaque-handle", "operation-123")
	if err != nil { t.Fatal(err) }
	req := fake.provisioningRequest
	if req.GetProvisioningHandle() != "opaque-handle" || req.GetOperationId() != "operation-123" ||
		req.GetCredentialRef() != "cred-pending" || len(req.GetDek()) != 32 {
		t.Fatalf("unexpected provisioning request: %#v", req)
	}
	if _, err := provider.WrapProvisioningDEK(context.Background(), "cred-pending", []byte{1}, "h", "op"); !errors.Is(err, ErrInvalidCredentialEnvelope) {
		t.Fatalf("malformed DEK error = %v", err)
	}
}

func TestHostKeyProviderMapsRemoteErrors(t *testing.T) {
	tests := []struct {
		name string
		code codes.Code
		want error
	}{
		{"authorization", codes.PermissionDenied, ErrCredentialKeyAuthorization},
		{"authentication", codes.DataLoss, ErrCredentialKeyAuthentication},
		{"provisioning rejected", codes.FailedPrecondition, ErrCredentialProvisioningRejected},
		{"unavailable", codes.Unavailable, ErrCredentialKeyUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeCredentialKeyRPC{err: status.Error(tt.code, "opaque")}
			provider := &HostKeyProvider{client: fake}
			_, err := provider.WrapProvisioningDEK(context.Background(), "cred", bytes.Repeat([]byte{1}, 32), "handle", "op")
			if !errors.Is(err, tt.want) { t.Fatalf("error = %v, want %v", err, tt.want) }
		})
	}
}

func TestValidateHostKeyProviderConfig(t *testing.T) {
	for _, path := range []string{"", "relative.sock", "/tmp/has space.sock", "/tmp/"+string(bytes.Repeat([]byte{'a'}, 108))} {
		if err := validateHostKeyProviderConfig(HostKeyProviderConfig{UnixSocketPath:path}); !errors.Is(err, ErrCredentialKeyClientConfig) {
			t.Fatalf("path %q error = %v, want config error", path, err)
		}
	}
	if err := validateHostKeyProviderConfig(HostKeyProviderConfig{UnixSocketPath:"/run/pride/credential.sock"}); err != nil { t.Fatal(err) }
}
