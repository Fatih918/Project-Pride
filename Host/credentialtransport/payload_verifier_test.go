package credentialtransport

import (
	"context"
	"errors"
	"testing"

	"pride-host/credentialkeys"
	"pride-host/credentialledger"
	credentiallifecyclepb "pride-host/credentialtransport/gen/pride/credentials/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type payloadVerificationRPCStub struct {
	err error
	calls int
	ref string
}

func (s *payloadVerificationRPCStub) VerifyCredentialPayload(_ context.Context, req *credentiallifecyclepb.VerifyCredentialPayloadRequest, _ ...grpc.CallOption) (*credentiallifecyclepb.VerifyCredentialPayloadResponse, error) {
	s.calls++
	if req != nil {
		s.ref = req.GetCredentialRef()
	}
	if s.err != nil {
		return nil, s.err
	}
	return &credentiallifecyclepb.VerifyCredentialPayloadResponse{}, nil
}

func TestPayloadVerifierSendsOnlyValidatedReference(t *testing.T) {
	stub := &payloadVerificationRPCStub{}
	verifier, err := NewPayloadVerifier(stub)
	if err != nil {
		t.Fatal(err)
	}
	key := credentialledger.Key{
		InstallationID: "installation-1",
		WorkloadID: "ai-module",
		Purpose: credentialkeys.PurposeAICredentialStorage,
		CredentialRef: "cred_host_issued",
	}
	if err := verifier.VerifyCredential(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	if stub.calls != 1 || stub.ref != key.CredentialRef {
		t.Fatalf("RPC calls/ref = %d/%q", stub.calls, stub.ref)
	}
}

func TestPayloadVerifierRejectsInvalidOwnershipKeyWithoutRPC(t *testing.T) {
	stub := &payloadVerificationRPCStub{}
	verifier, _ := NewPayloadVerifier(stub)
	if err := verifier.VerifyCredential(context.Background(), credentialledger.Key{}); !errors.Is(err, credentialledger.ErrInvalidRecord) {
		t.Fatalf("error = %v, want ErrInvalidRecord", err)
	}
	if stub.calls != 0 {
		t.Fatalf("invalid key caused %d RPC calls", stub.calls)
	}
}

func TestPayloadVerifierMapsRemoteErrors(t *testing.T) {
	tests := []struct {
		name string
		code codes.Code
		want error
	}{
		{name: "missing", code: codes.NotFound, want: ErrPayloadNotFound},
		{name: "rejected", code: codes.FailedPrecondition, want: ErrPayloadVerificationRejected},
		{name: "invalid", code: codes.InvalidArgument, want: credentialledger.ErrInvalidRecord},
		{name: "auth", code: codes.Unauthenticated, want: ErrLifecycleRemoteAuth},
		{name: "unavailable", code: codes.Unavailable, want: ErrLifecycleUnavailable},
		{name: "deadline", code: codes.DeadlineExceeded, want: context.DeadlineExceeded},
		{name: "canceled", code: codes.Canceled, want: context.Canceled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := &payloadVerificationRPCStub{err: status.Error(tt.code, "private remote detail")}
			verifier, _ := NewPayloadVerifier(stub)
			key := credentialledger.Key{
				InstallationID: "installation-1",
				WorkloadID: "ai-module",
				Purpose: credentialkeys.PurposeAICredentialStorage,
				CredentialRef: "cred_123",
			}
			err := verifier.VerifyCredential(context.Background(), key)
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			if err != nil && err.Error() == "private remote detail" {
				t.Fatal("remote internal detail leaked")
			}
		})
	}
}

func TestPayloadVerifierHonorsCanceledContextWithoutRPC(t *testing.T) {
	stub := &payloadVerificationRPCStub{}
	verifier, _ := NewPayloadVerifier(stub)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	key := credentialledger.Key{
		InstallationID: "installation-1",
		WorkloadID: "ai-module",
		Purpose: credentialkeys.PurposeAICredentialStorage,
		CredentialRef: "cred_123",
	}
	if err := verifier.VerifyCredential(ctx, key); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if stub.calls != 0 {
		t.Fatalf("canceled context dispatched %d RPCs", stub.calls)
	}
}
