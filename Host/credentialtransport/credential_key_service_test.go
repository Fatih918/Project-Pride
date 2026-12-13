package credentialtransport

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"pride-host/credentialkeys"
	"pride-host/keystore"
	cryptographypb "pride-host/credentialtransport/gen/pride/cryptography/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

type memoryKeyStore struct{ key []byte }
func (s *memoryKeyStore) Active(context.Context) (keystore.Key, error) { return keystore.Key{ID:"test-kek-1", Material:append([]byte(nil),s.key...)},nil }
func (s *memoryKeyStore) Get(ctx context.Context, _ string) (keystore.Key,error) { return s.Active(ctx) }
func (s *memoryKeyStore) Rotate(ctx context.Context) (keystore.Key,error) { return s.Active(ctx) }

type allowAllAuthorizer struct{}
func (allowAllAuthorizer) Authorize(context.Context, credentialkeys.Principal, uint32, string) error { return nil }
type denyAuthorizer struct{}
func (denyAuthorizer) Authorize(context.Context, credentialkeys.Principal, uint32, string) error { return errors.New("denied") }

func newTestCredentialKeyServer(t *testing.T, auth credentialkeys.Authorizer) *CredentialKeyServiceServer {
	t.Helper()
	service, err := credentialkeys.NewService(&memoryKeyStore{key:bytes.Repeat([]byte{0x7a},keystore.KeySize)},auth)
	if err != nil { t.Fatal(err) }
	server, err := NewCredentialKeyServiceServer(service)
	if err != nil { t.Fatal(err) }
	return server
}
func testPrincipalContext() context.Context {
	p:=credentialkeys.Principal{RegistrationID:"11111111111111111111111111111111",InstallationID:"installation-test",WorkloadID:"ai-module"}
	return context.WithValue(context.Background(),principalContextKey{},p)
}
func validWrapRequest() *cryptographypb.WrapCredentialDEKRequest {
	return &cryptographypb.WrapCredentialDEKRequest{
		RequestId:"request-1",
		Purpose:cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef:"cred_test",EnvelopeVersion:credentialkeys.EnvelopeVersionV1,
		CipherSuite:cryptographypb.CredentialEnvelopeCipherSuite_CREDENTIAL_ENVELOPE_CIPHER_SUITE_AES_256_GCM,
		Dek:bytes.Repeat([]byte{0x2b},32),
	}
}

func TestCredentialKeyServiceRequiresAuthenticatedPrincipal(t *testing.T) {
	server:=newTestCredentialKeyServer(t,allowAllAuthorizer{})
	_,err:=server.WrapCredentialDEK(context.Background(),validWrapRequest())
	if status.Code(err)!=codes.Unauthenticated { t.Fatalf("expected Unauthenticated, got %v",err) }
}

func TestCredentialKeyServiceWrapAndUnwrapRoundTrip(t *testing.T) {
	server:=newTestCredentialKeyServer(t,allowAllAuthorizer{})
	ctx:=testPrincipalContext()
	original:=validWrapRequest().GetDek()
	wrapped,err:=server.WrapCredentialDEK(ctx,validWrapRequest())
	if err!=nil { t.Fatal(err) }
	if wrapped.GetKeyId()!="test-kek-1" || len(wrapped.GetWrappingNonce())!=12 || len(wrapped.GetWrappedDek())!=48 {
		t.Fatalf("unexpected wrapped envelope: key=%q nonce=%d wrapped=%d",wrapped.GetKeyId(),len(wrapped.GetWrappingNonce()),len(wrapped.GetWrappedDek()))
	}
	unwrapped,err:=server.UnwrapCredentialDEK(ctx,&cryptographypb.UnwrapCredentialDEKRequest{
		Purpose:cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef:"cred_test",EnvelopeVersion:credentialkeys.EnvelopeVersionV1,
		CipherSuite:cryptographypb.CredentialEnvelopeCipherSuite_CREDENTIAL_ENVELOPE_CIPHER_SUITE_AES_256_GCM,
		KeyId:wrapped.GetKeyId(),WrappingNonce:wrapped.GetWrappingNonce(),WrappedDek:wrapped.GetWrappedDek(),
	})
	if err!=nil { t.Fatal(err) }
	if !bytes.Equal(unwrapped.GetDek(),original) { t.Fatal("unwrapped DEK does not match original") }
}

func TestCredentialKeyServiceRejectsUnknownPurposeAndNilRequest(t *testing.T) {
	server:=newTestCredentialKeyServer(t,allowAllAuthorizer{})
	if _,err:=server.WrapCredentialDEK(testPrincipalContext(),nil); status.Code(err)!=codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for nil request, got %v",err)
	}
	req:=validWrapRequest()
	req.Purpose=cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_UNSPECIFIED
	if _,err:=server.WrapCredentialDEK(testPrincipalContext(),req); status.Code(err)!=codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for unspecified purpose, got %v",err)
	}
}

func TestCredentialKeyServiceMapsAuthorizationFailure(t *testing.T) {
	server:=newTestCredentialKeyServer(t,denyAuthorizer{})
	_,err:=server.WrapCredentialDEK(testPrincipalContext(),validWrapRequest())
	if status.Code(err)!=codes.PermissionDenied { t.Fatalf("expected PermissionDenied, got %v",err) }
}

func TestCredentialKeyServiceDoesNotTrustPeerMetadataAsPrincipal(t *testing.T) {
	ctx:=peer.NewContext(context.Background(),&peer.Peer{AuthInfo:fakeAuthInfo{}})
	server:=newTestCredentialKeyServer(t,allowAllAuthorizer{})
	_,err:=server.WrapCredentialDEK(ctx,validWrapRequest())
	if status.Code(err)!=codes.Unauthenticated { t.Fatalf("expected Unauthenticated without interceptor principal, got %v",err) }
}

func TestCredentialKeyServiceMapsCancellationAndDeadline(t *testing.T) {
	server := newTestCredentialKeyServer(t, allowAllAuthorizer{})

	cancelled, cancel := context.WithCancel(testPrincipalContext())
	cancel()
	_, err := server.WrapCredentialDEK(cancelled, validWrapRequest())
	if status.Code(err) != codes.Canceled {
		t.Fatalf("expected Canceled for canceled context, got %v", err)
	}

	deadline, expire := context.WithDeadline(testPrincipalContext(), time.Now().Add(-time.Second))
	defer expire()
	_, err = server.WrapCredentialDEK(deadline, validWrapRequest())
	if status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("expected DeadlineExceeded for expired context, got %v", err)
	}
}

func TestCredentialKeyServiceRejectsOversizedDEKBeforeCopy(t *testing.T) {
	server := newTestCredentialKeyServer(t, allowAllAuthorizer{})
	req := validWrapRequest()
	req.Dek = bytes.Repeat([]byte{0x7f}, 33)
	_, err := server.WrapCredentialDEK(testPrincipalContext(), req)
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for non-32-byte DEK, got %v", err)
	}
}


type provisioningAllowAuthorizer struct {
	wantHandle string
	wantOperation string
	wantRef string
}

func (a provisioningAllowAuthorizer) ExecuteProvisioningWrap(
	ctx context.Context,
	installationID, workloadID string,
	purpose uint32,
	credentialRef, handle, operationID string,
	fingerprint [32]byte,
	execute func() error,
) error {
	if installationID != "installation-test" || workloadID != "ai-module" ||
		purpose != credentialkeys.PurposeAICredentialStorage ||
		credentialRef != a.wantRef || handle != a.wantHandle ||
		operationID != a.wantOperation || fingerprint == ([32]byte{}) {
		return credentialkeys.ErrNotAuthorized
	}
	return execute()
}

func newTestProvisioningCredentialKeyServer(t *testing.T, authorizer credentialkeys.ProvisioningAuthorizer) *CredentialKeyServiceServer {
	t.Helper()
	keyStore := &memoryKeyStore{key: bytes.Repeat([]byte{0x7a}, keystore.KeySize)}
	base, err := credentialkeys.NewService(keyStore, allowAllAuthorizer{})
	if err != nil { t.Fatal(err) }
	provisioning, err := credentialkeys.NewProvisioningService(keyStore, authorizer)
	if err != nil { t.Fatal(err) }
	server, err := NewCredentialKeyServiceServer(base, provisioning)
	if err != nil { t.Fatal(err) }
	return server
}

func validProvisioningWrapRequest() *cryptographypb.WrapProvisioningCredentialDEKRequest {
	return &cryptographypb.WrapProvisioningCredentialDEKRequest{
		OperationId: "operation-01",
		ProvisioningHandle: "opaque-one-time-handle",
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: "cred_pending_01",
		EnvelopeVersion: credentialkeys.EnvelopeVersionV1,
		CipherSuite: cryptographypb.CredentialEnvelopeCipherSuite_CREDENTIAL_ENVELOPE_CIPHER_SUITE_AES_256_GCM,
		Dek: bytes.Repeat([]byte{0x31}, 32),
	}
}

func TestWrapProvisioningCredentialDEKUsesExactPendingAttempt(t *testing.T) {
	server := newTestProvisioningCredentialKeyServer(t, provisioningAllowAuthorizer{
		wantHandle: "opaque-one-time-handle",
		wantOperation: "operation-01",
		wantRef: "cred_pending_01",
	})
	response, err := server.WrapProvisioningCredentialDEK(testPrincipalContext(), validProvisioningWrapRequest())
	if err != nil { t.Fatal(err) }
	if response.GetKeyId() != "test-kek-1" || len(response.GetWrappingNonce()) != 12 || len(response.GetWrappedDek()) != 48 {
		t.Fatalf("unexpected wrapped response: key=%q nonce=%d ciphertext=%d", response.GetKeyId(), len(response.GetWrappingNonce()), len(response.GetWrappedDek()))
	}
}

func TestWrapProvisioningCredentialDEKRequiresAuthenticatedPrincipal(t *testing.T) {
	server := newTestProvisioningCredentialKeyServer(t, provisioningAllowAuthorizer{})
	_, err := server.WrapProvisioningCredentialDEK(context.Background(), validProvisioningWrapRequest())
	if status.Code(err) != codes.Unauthenticated { t.Fatalf("expected Unauthenticated, got %v", err) }
}

func TestWrapProvisioningCredentialDEKRejectsInvalidRequestAndMissingService(t *testing.T) {
	server := newTestProvisioningCredentialKeyServer(t, provisioningAllowAuthorizer{})
	if _, err := server.WrapProvisioningCredentialDEK(testPrincipalContext(), nil); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for nil request, got %v", err)
	}
	bad := validProvisioningWrapRequest()
	bad.Dek = bad.Dek[:31]
	if _, err := server.WrapProvisioningCredentialDEK(testPrincipalContext(), bad); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for malformed DEK, got %v", err)
	}
	base, err := credentialkeys.NewService(&memoryKeyStore{key: bytes.Repeat([]byte{0x7a}, keystore.KeySize)}, allowAllAuthorizer{})
	if err != nil { t.Fatal(err) }
	withoutProvisioning, err := NewCredentialKeyServiceServer(base)
	if err != nil { t.Fatal(err) }
	if _, err := withoutProvisioning.WrapProvisioningCredentialDEK(testPrincipalContext(), validProvisioningWrapRequest()); status.Code(err) != codes.Unavailable {
		t.Fatalf("expected Unavailable without provisioning service, got %v", err)
	}
}

func TestWrapProvisioningCredentialDEKRejectsWrongAttempt(t *testing.T) {
	server := newTestProvisioningCredentialKeyServer(t, provisioningAllowAuthorizer{
		wantHandle: "another-handle",
		wantOperation: "operation-01",
		wantRef: "cred_pending_01",
	})
	_, err := server.WrapProvisioningCredentialDEK(testPrincipalContext(), validProvisioningWrapRequest())
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied for wrong provisioning attempt, got %v", err)
	}
}


func TestCredentialKeyServiceMapsDEKAuthenticationFailureToDataLoss(t *testing.T) {
	err := mapCredentialKeyError(credentialkeys.ErrAuthenticationFailed)
	if status.Code(err) != codes.DataLoss {
		t.Fatalf("authentication failure status = %v, want DataLoss", status.Code(err))
	}
}
