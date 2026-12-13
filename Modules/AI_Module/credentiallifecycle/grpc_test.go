package credentiallifecycle

import (
	"context"
	"errors"
	"testing"

	"pride-ai-module/credential"
	credentiallifecyclepb "pride-ai-module/pride/credentials/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type grpcInUseStore struct{ credential.Store }
func (grpcInUseStore) Delete(context.Context, string) error { return credential.ErrInUse }

func TestGRPCDeleteCredentialPayloadIsIdempotent(t *testing.T) {
	store := credential.NewMemoryStore()
	credentials := credential.NewService(store)
	ref, err := credentials.Create(context.Background(), []byte("secret"))
	if err != nil { t.Fatal(err) }
	service, _ := NewPayloadService(credentials)
	handler, err := NewGRPCServer(service)
	if err != nil { t.Fatal(err) }
	req := &credentiallifecyclepb.DeleteCredentialPayloadRequest{CredentialRef: ref}
	for i := 0; i < 2; i++ {
		if _, err := handler.DeleteCredentialPayload(context.Background(), req); err != nil {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
}

func TestGRPCDeleteCredentialPayloadMapsInUseToFailedPrecondition(t *testing.T) {
	service, _ := NewPayloadService(credential.NewService(grpcInUseStore{}))
	handler, _ := NewGRPCServer(service)
	_, err := handler.DeleteCredentialPayload(context.Background(), &credentiallifecyclepb.DeleteCredentialPayloadRequest{CredentialRef:"cred_shared"})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("status = %v, want FailedPrecondition", status.Code(err))
	}
}

func TestGRPCDeleteCredentialPayloadRejectsInvalidRequest(t *testing.T) {
	service, _ := NewPayloadService(credential.NewService(credential.NewMemoryStore()))
	handler, _ := NewGRPCServer(service)
	requests := []*credentiallifecyclepb.DeleteCredentialPayloadRequest{nil, {CredentialRef:""}}
	for _, req := range requests {
		_, err := handler.DeleteCredentialPayload(context.Background(), req)
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("status = %v, want InvalidArgument", status.Code(err))
		}
	}
}

func TestGRPCDeleteCredentialPayloadDoesNotLeakStorageError(t *testing.T) {
	service, _ := NewPayloadService(credential.NewService(failingDeleteStore{}))
	handler, _ := NewGRPCServer(service)
	_, err := handler.DeleteCredentialPayload(context.Background(), &credentiallifecyclepb.DeleteCredentialPayloadRequest{CredentialRef:"cred_test"})
	if status.Code(err) != codes.Internal || status.Convert(err).Message() != "credential payload deletion failed" {
		t.Fatalf("unexpected storage error mapping: %v", err)
	}
}

type failingDeleteStore struct{ credential.Store }
func (failingDeleteStore) Delete(context.Context, string) error { return errors.New("private storage detail") }
