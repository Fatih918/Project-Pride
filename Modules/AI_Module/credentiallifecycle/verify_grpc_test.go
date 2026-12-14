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

type grpcPayloadVerificationStore struct {
	credential.Store
	err error
}

func (s grpcPayloadVerificationStore) VerifyPayload(context.Context, string) error {
	return s.err
}

func TestGRPCVerifyCredentialPayloadMapsResults(t *testing.T) {
	tests := []struct {
		name string
		err error
		want codes.Code
	}{
		{name: "missing", err: credential.ErrNotFound, want: codes.NotFound},
		{name: "malformed", err: credential.ErrInvalidCredentialEnvelope, want: codes.FailedPrecondition},
		{name: "unsupported", err: credential.ErrUnsupportedCredentialEnvelope, want: codes.FailedPrecondition},
		{name: "unavailable", err: credential.ErrPayloadVerificationUnavailable, want: codes.Unavailable},
		{name: "internal", err: errors.New("private storage detail"), want: codes.Internal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, _ := NewPayloadService(credential.NewService(grpcPayloadVerificationStore{
				Store: credential.NewMemoryStore(),
				err: tt.err,
			}))
			handler, _ := NewGRPCServer(service)
			_, err := handler.VerifyCredentialPayload(context.Background(), &credentiallifecyclepb.VerifyCredentialPayloadRequest{
				CredentialRef: "cred_verify",
			})
			if status.Code(err) != tt.want {
				t.Fatalf("status = %v, want %v", status.Code(err), tt.want)
			}
			if tt.want == codes.Internal && status.Convert(err).Message() != "credential payload verification failed" {
				t.Fatalf("internal message leaked detail: %v", err)
			}
		})
	}
}

func TestGRPCVerifyCredentialPayloadRejectsInvalidRequest(t *testing.T) {
	service, _ := NewPayloadService(credential.NewService(credential.NewMemoryStore()))
	handler, _ := NewGRPCServer(service)
	for _, req := range []*credentiallifecyclepb.VerifyCredentialPayloadRequest{nil, {CredentialRef: ""}} {
		_, err := handler.VerifyCredentialPayload(context.Background(), req)
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("status = %v, want InvalidArgument", status.Code(err))
		}
	}
}
