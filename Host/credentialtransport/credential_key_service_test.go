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
