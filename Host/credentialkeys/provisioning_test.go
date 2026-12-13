package credentialkeys

import (
	"bytes"
	"context"
	"testing"

	"pride-host/keystore"
)

type provisioningAuthorizerFunc func(context.Context, string, string, uint32, string, string, string, [32]byte, func() error) error

func (f provisioningAuthorizerFunc) ExecuteProvisioningWrap(ctx context.Context, installationID, workloadID string, purpose uint32, ref, handle, operationID string, fingerprint [32]byte, execute func() error) error {
	return f(ctx, installationID, workloadID, purpose, ref, handle, operationID, fingerprint, execute)
}

func TestProvisioningServiceWrapsOnlyInsideHostAuthorizationCallback(t *testing.T) {
	keys := newMemoryKeys()
	if _, err := keys.Rotate(context.Background()); err != nil { t.Fatal(err) }
	calls := 0
	authorizer := provisioningAuthorizerFunc(func(ctx context.Context, installationID, workloadID string, purpose uint32, ref, handle, operationID string, fingerprint [32]byte, execute func() error) error {
		calls++
		if installationID != "install-1" || workloadID != "ai-module" || purpose != PurposeAICredentialStorage ||
			ref != "credential-A" || handle != "opaque-handle" || operationID != "operation-1" || fingerprint == ([32]byte{}) {
			t.Fatal("provisioning authorization received incorrect binding")
		}
		return execute()
	})
	service, err := NewProvisioningService(keys, authorizer)
	if err != nil { t.Fatal(err) }
	dek := bytes.Repeat([]byte{0x5a}, dekSize)
	wrapped, err := service.WrapForProvisioning(context.Background(), ProvisioningWrapRequest{
		Principal: testPrincipal(), Purpose: PurposeAICredentialStorage, CredentialRef: "credential-A",
		EnvelopeVersion: EnvelopeVersionV1, CipherSuite: CipherSuiteAES256GCM,
		ProvisioningHandle: "opaque-handle", OperationID: "operation-1", DEK: dek,
	})
	if err != nil { t.Fatal(err) }
	if calls != 1 || wrapped.KeyID != keys.active || len(wrapped.Nonce) != nonceSize || len(wrapped.WrappedDEK) != wrappedSize {
		t.Fatalf("unexpected provisioning wrap result: calls=%d response=%+v", calls, wrapped)
	}
	activeService, err := NewService(keys, &allowAuthorizer{})
	if err != nil { t.Fatal(err) }
	unwrapped, err := activeService.Unwrap(context.Background(), UnwrapRequest{
		Principal: testPrincipal(), Purpose: PurposeAICredentialStorage, CredentialRef: "credential-A",
		EnvelopeVersion: EnvelopeVersionV1, CipherSuite: CipherSuiteAES256GCM,
		KeyID: wrapped.KeyID, Nonce: wrapped.Nonce, WrappedDEK: wrapped.WrappedDEK,
	})
	if err != nil { t.Fatal(err) }
	if !bytes.Equal(unwrapped, dek) { t.Fatal("provisioning wrapped DEK did not round-trip") }
	clear(unwrapped)
}

func TestProvisioningServiceRejectsMalformedOperationBeforeHostCallback(t *testing.T) {
	keys := newMemoryKeys()
	if _, err := keys.Rotate(context.Background()); err != nil { t.Fatal(err) }
	called := false
	authorizer := provisioningAuthorizerFunc(func(context.Context, string, string, uint32, string, string, string, [32]byte, func() error) error {
		called = true
		return nil
	})
	service, err := NewProvisioningService(keys, authorizer)
	if err != nil { t.Fatal(err) }
	_, err = service.WrapForProvisioning(context.Background(), ProvisioningWrapRequest{
		Principal: testPrincipal(), Purpose: PurposeAICredentialStorage, CredentialRef: "credential-A",
		EnvelopeVersion: EnvelopeVersionV1, CipherSuite: CipherSuiteAES256GCM,
		ProvisioningHandle: "opaque-handle", OperationID: "invalid operation", DEK: bytes.Repeat([]byte{1}, dekSize),
	})
	if err == nil { t.Fatal("malformed operation ID accepted") }
	if called { t.Fatal("Host callback invoked for malformed request") }
}

// Compile-time assertion that the fake KEK store remains compatible with the
// provisioning service's cryptographic dependency.
var _ keystore.Store = (*memoryKeys)(nil)
