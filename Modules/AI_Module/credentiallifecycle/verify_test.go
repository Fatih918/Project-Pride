package credentiallifecycle

import (
	"context"
	"errors"
	"testing"

	"pride-ai-module/credential"
)

type payloadVerificationStore struct {
	credential.Store
	err error
	ref string
	calls int
}

func (s *payloadVerificationStore) VerifyPayload(_ context.Context, ref string) error {
	s.calls++
	s.ref = ref
	return s.err
}

func TestPayloadServiceVerifyCredentialDelegatesExactReference(t *testing.T) {
	store := &payloadVerificationStore{Store: credential.NewMemoryStore()}
	service, err := NewPayloadService(credential.NewService(store))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.VerifyCredential(context.Background(), "cred_host_issued"); err != nil {
		t.Fatal(err)
	}
	if store.calls != 1 || store.ref != "cred_host_issued" {
		t.Fatalf("verification calls/ref = %d/%q", store.calls, store.ref)
	}
}

func TestPayloadServiceVerifyCredentialPreservesVerificationFailure(t *testing.T) {
	want := errors.New("invalid stored envelope")
	store := &payloadVerificationStore{Store: credential.NewMemoryStore(), err: want}
	service, _ := NewPayloadService(credential.NewService(store))
	if err := service.VerifyCredential(context.Background(), "cred_bad"); !errors.Is(err, want) {
		t.Fatalf("error = %v, want wrapped verification error", err)
	}
}

func TestPayloadServiceVerifyCredentialRejectsInvalidInputs(t *testing.T) {
	service, _ := NewPayloadService(credential.NewService(credential.NewMemoryStore()))
	if err := service.VerifyCredential(nil, "cred_test"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("nil context error = %v", err)
	}
	if err := service.VerifyCredential(context.Background(), ""); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty reference error = %v", err)
	}
}
