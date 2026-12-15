//go:build linux

package credential

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"time"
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
	beginRequest *cryptographypb.BeginCredentialProvisioningRequest
	beginResponse *cryptographypb.BeginCredentialProvisioningResponse
	activateRequest *cryptographypb.ActivateCredentialProvisioningRequest
	activateResponse *cryptographypb.ActivateCredentialProvisioningResponse
	revokeRequest *cryptographypb.RevokeCredentialRequest
	revokeResponse *cryptographypb.RevokeCredentialResponse
	statusRequest *cryptographypb.GetCredentialProvisioningStatusRequest
	statusResponse *cryptographypb.GetCredentialProvisioningStatusResponse
	err error
}

func (f *fakeCredentialKeyRPC) BeginCredentialProvisioning(_ context.Context, req *cryptographypb.BeginCredentialProvisioningRequest, _ ...grpc.CallOption) (*cryptographypb.BeginCredentialProvisioningResponse, error) {
	f.beginRequest = req
	return f.beginResponse, f.err
}
func (f *fakeCredentialKeyRPC) ActivateCredentialProvisioning(_ context.Context, req *cryptographypb.ActivateCredentialProvisioningRequest, _ ...grpc.CallOption) (*cryptographypb.ActivateCredentialProvisioningResponse, error) {
	f.activateRequest = req
	return f.activateResponse, f.err
}
func (f *fakeCredentialKeyRPC) RevokeCredential(_ context.Context, req *cryptographypb.RevokeCredentialRequest, _ ...grpc.CallOption) (*cryptographypb.RevokeCredentialResponse, error) {
	f.revokeRequest = req
	return f.revokeResponse, f.err
}
func (f *fakeCredentialKeyRPC) GetCredentialProvisioningStatus(_ context.Context, req *cryptographypb.GetCredentialProvisioningStatusRequest, _ ...grpc.CallOption) (*cryptographypb.GetCredentialProvisioningStatusResponse,error) {
	f.statusRequest=req
	return f.statusResponse,f.err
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

func TestHostKeyProviderBeginsAndActivatesHostIssuedCredential(t *testing.T) {
	expires := time.Now().Add(5 * time.Minute)
	fake := &fakeCredentialKeyRPC{
		beginResponse: &cryptographypb.BeginCredentialProvisioningResponse{
			CredentialRef: "cred_host_issued",
			ProvisioningHandle: "one-time-handle",
			ExpiresAtUnixMs: expires.UnixMilli(),
			State: cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_PENDING,
		},
		activateResponse: &cryptographypb.ActivateCredentialProvisioningResponse{},
	}
	provider := &HostKeyProvider{client: fake}
	session, err := provider.BeginCredentialProvisioning(context.Background(), 5*time.Minute, "request-id-001")
	if err != nil { t.Fatal(err) }
	if session.CredentialRef != "cred_host_issued" || session.Handle != "one-time-handle" || !session.ExpiresAt.Equal(time.UnixMilli(expires.UnixMilli()).UTC()) {
		t.Fatalf("unexpected provisioning session: %#v", session)
	}
	if fake.beginRequest.GetPurpose() != cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE || fake.beginRequest.GetTtlSeconds() != 300 || fake.beginRequest.GetRequestId() != "request-id-001" {
		t.Fatalf("unexpected Begin request: %#v", fake.beginRequest)
	}
	if err := provider.ActivateCredentialProvisioning(context.Background(), session.CredentialRef, session.Handle); err != nil {
		t.Fatal(err)
	}
	if fake.activateRequest.GetCredentialRef() != session.CredentialRef || fake.activateRequest.GetProvisioningHandle() != session.Handle {
		t.Fatalf("activation did not reuse Host-issued session: %#v", fake.activateRequest)
	}
}

func TestHostKeyProviderRejectsMalformedProvisioningSession(t *testing.T) {
	fake := &fakeCredentialKeyRPC{beginResponse: &cryptographypb.BeginCredentialProvisioningResponse{
		CredentialRef: "cred_host_issued",
		ProvisioningHandle: "handle",
		ExpiresAtUnixMs: time.Now().Add(-time.Minute).UnixMilli(),
	}}
	provider := &HostKeyProvider{client: fake}
	if _, err := provider.BeginCredentialProvisioning(context.Background(), time.Minute, "request-id-invalid"); !errors.Is(err, ErrInvalidCredentialProvisioningSession) {
		t.Fatalf("error = %v", err)
	}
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
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid())
	if err := validateHostKeyProviderConfig(HostKeyProviderConfig{UnixSocketPath:"/run/pride/credential.sock", ExpectedHostUID:&uid, ExpectedHostGID:&gid}); err != nil { t.Fatal(err) }
}


type localHostKeyRPCServer struct {
	cryptographypb.UnimplementedCredentialKeyServiceServer
}

func (localHostKeyRPCServer) BeginCredentialProvisioning(_ context.Context, req *cryptographypb.BeginCredentialProvisioningRequest) (*cryptographypb.BeginCredentialProvisioningResponse, error) {
	return &cryptographypb.BeginCredentialProvisioningResponse{
		CredentialRef: "cred_local_host",
		ProvisioningHandle: "local-handle",
		ExpiresAtUnixMs: time.Now().Add(time.Minute).UnixMilli(),
		State: cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_PENDING,
	}, nil
}
func (localHostKeyRPCServer) ActivateCredentialProvisioning(_ context.Context, req *cryptographypb.ActivateCredentialProvisioningRequest) (*cryptographypb.ActivateCredentialProvisioningResponse, error) {
	if req.GetCredentialRef() == "" || req.GetProvisioningHandle() == "" { return nil, status.Error(codes.InvalidArgument, "missing activation identity") }
	return &cryptographypb.ActivateCredentialProvisioningResponse{}, nil
}
func (localHostKeyRPCServer) GetCredentialProvisioningStatus(_ context.Context, req *cryptographypb.GetCredentialProvisioningStatusRequest) (*cryptographypb.GetCredentialProvisioningStatusResponse,error) {
	return &cryptographypb.GetCredentialProvisioningStatusResponse{State:cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_PENDING},nil
}
func (localHostKeyRPCServer) WrapCredentialDEK(_ context.Context, req *cryptographypb.WrapCredentialDEKRequest) (*cryptographypb.WrapCredentialDEKResponse, error) {
	if len(req.GetDek()) != 32 { return nil, status.Error(codes.InvalidArgument, "bad DEK") }
	return &cryptographypb.WrapCredentialDEKResponse{
		KeyId: "local-host-kek", WrappingNonce: bytes.Repeat([]byte{0x19}, 12), WrappedDek: bytes.Repeat([]byte{0x29}, 48),
	}, nil
}
func (localHostKeyRPCServer) UnwrapCredentialDEK(_ context.Context, _ *cryptographypb.UnwrapCredentialDEKRequest) (*cryptographypb.UnwrapCredentialDEKResponse, error) {
	return &cryptographypb.UnwrapCredentialDEKResponse{Dek: bytes.Repeat([]byte{0x39}, 32)}, nil
}
func (localHostKeyRPCServer) WrapProvisioningCredentialDEK(_ context.Context, req *cryptographypb.WrapProvisioningCredentialDEKRequest) (*cryptographypb.WrapProvisioningCredentialDEKResponse, error) {
	if req.GetProvisioningHandle() == "" || req.GetOperationId() == "" { return nil, status.Error(codes.InvalidArgument, "missing provisioning context") }
	return &cryptographypb.WrapProvisioningCredentialDEKResponse{
		KeyId: "local-host-kek", WrappingNonce: bytes.Repeat([]byte{0x49}, 12), WrappedDek: bytes.Repeat([]byte{0x59}, 48),
	}, nil
}

func TestHostKeyProviderConnectsOnlyThroughConfiguredUnixSocket(t *testing.T) {
	socketPath := t.TempDir() + "/host-credential.sock"
	listener, err := net.Listen("unix", socketPath)
	if err != nil { t.Fatal(err) }
	server := grpc.NewServer()
	cryptographypb.RegisterCredentialKeyServiceServer(server, localHostKeyRPCServer{})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid())
	provider, err := NewHostKeyProvider(ctx, HostKeyProviderConfig{UnixSocketPath: socketPath, ExpectedHostUID:&uid, ExpectedHostGID:&gid})
	if err != nil { t.Fatal(err) }
	defer provider.Close()

	wrapped, err := provider.WrapDEK(ctx, "cred-local", bytes.Repeat([]byte{0x11}, 32))
	if err != nil { t.Fatal(err) }
	if wrapped.KeyID != "local-host-kek" || len(wrapped.Nonce) != 12 || len(wrapped.Ciphertext) != 48 {
		t.Fatalf("unexpected local Host response: %#v", wrapped)
	}
	provisioned, err := provider.WrapProvisioningDEK(ctx, "cred-pending", bytes.Repeat([]byte{0x22}, 32), "handle-1", "operation-1")
	if err != nil { t.Fatal(err) }
	if provisioned.KeyID != "local-host-kek" { t.Fatalf("unexpected provisioning key ID %q", provisioned.KeyID) }
}


func TestVerifyHostPeerCredentialsRejectsUnexpectedServerIdentity(t *testing.T) {
	socketPath := t.TempDir() + "/host-peer.sock"
	listener, err := net.Listen("unix", socketPath)
	if err != nil { t.Fatal(err) }
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() { conn, err := listener.Accept(); if err == nil { accepted <- conn } }()
	client, err := net.Dial("unix", socketPath)
	if err != nil { t.Fatal(err) }
	defer client.Close()
	serverConn := <-accepted
	defer serverConn.Close()

	wrongUID, gid := uint32(os.Getuid()+1), uint32(os.Getgid())
	err = verifyHostPeerCredentials(client, HostKeyProviderConfig{
		UnixSocketPath: socketPath, ExpectedHostUID: &wrongUID, ExpectedHostGID: &gid,
	})
	if !errors.Is(err, ErrCredentialKeyPeerAuthentication) {
		t.Fatalf("unexpected server identity error = %v", err)
	}
}


func TestHostKeyProviderRevokesHostOwnedCredential(t *testing.T) {
	fake := &fakeCredentialKeyRPC{revokeResponse: &cryptographypb.RevokeCredentialResponse{}}
	provider := &HostKeyProvider{client: fake}
	if err := provider.RevokeCredential(context.Background(), "cred_host_issued"); err != nil {
		t.Fatal(err)
	}
	if fake.revokeRequest.GetCredentialRef() != "cred_host_issued" ||
		fake.revokeRequest.GetPurpose() != cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE {
		t.Fatalf("unexpected revoke request: %+v", fake.revokeRequest)
	}
}

func TestHostKeyProviderReadsOwnerScopedProvisioningStatus(t *testing.T) {
	fake:=&fakeCredentialKeyRPC{statusResponse:&cryptographypb.GetCredentialProvisioningStatusResponse{
		State:cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_ACTIVE,
	}}
	provider:=&HostKeyProvider{client:fake}
	state,err:=provider.GetCredentialProvisioningStatus(context.Background(),"cred_status")
	if err!=nil{t.Fatal(err)}
	if state!=CredentialProvisioningActive{t.Fatalf("state=%q, want active",state)}
	if fake.statusRequest.GetCredentialRef()!="cred_status" || fake.statusRequest.GetPurpose()!=cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE{
		t.Fatalf("unexpected status request: %+v",fake.statusRequest)
	}
}
