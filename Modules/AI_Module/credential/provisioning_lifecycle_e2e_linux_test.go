//go:build linux

package credential

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	cryptographypb "pride-ai-module/pride/cryptography/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// provisioningLifecycleRPC models the Host contract at the process boundary.
// KEK bytes and ownership state stay inside this test Host; the AI Module only
// sees the authenticated RPC contract and wrapped DEK envelope.
type provisioningLifecycleRPC struct {
	kek       []byte
	pending   map[string]string
	active    map[string]bool
	nextRef   string
	payload   func(string) ([]byte, error)
	delete    func(string) error
}

func newProvisioningLifecycleRPC() *provisioningLifecycleRPC {
	return &provisioningLifecycleRPC{
		kek:     bytes.Repeat([]byte{0x6d}, 32),
		pending: make(map[string]string),
		active:  make(map[string]bool),
		nextRef: "cred_host_lifecycle_e2e",
	}
}

func (h *provisioningLifecycleRPC) wrap(ref string, dek []byte) (*cryptographypb.WrapProvisioningCredentialDEKResponse, error) {
	block, err := aes.NewCipher(h.kek)
	if err != nil { return nil, err }
	aead, err := cipher.NewGCM(block)
	if err != nil { return nil, err }
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil { return nil, err }
	sealed := aead.Seal(nil, nonce, dek, []byte("PRIDE-HOST-KEK:"+ref))
	return &cryptographypb.WrapProvisioningCredentialDEKResponse{
		KeyId: "test-host-kek-v1", WrappingNonce: nonce, WrappedDek: sealed,
	}, nil
}

func (h *provisioningLifecycleRPC) BeginCredentialProvisioning(_ context.Context, req *cryptographypb.BeginCredentialProvisioningRequest, _ ...grpc.CallOption) (*cryptographypb.BeginCredentialProvisioningResponse, error) {
	if req.GetTtlSeconds() == 0 || req.GetPurpose() != cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE {
		return nil, status.Error(codes.InvalidArgument, "invalid provisioning request")
	}
	handle := "host-issued-one-time-handle"
	h.pending[h.nextRef] = handle
	return &cryptographypb.BeginCredentialProvisioningResponse{
		CredentialRef: h.nextRef, ProvisioningHandle: handle,
		ExpiresAtUnixMs: time.Now().Add(time.Duration(req.GetTtlSeconds()) * time.Second).UnixMilli(),
	}, nil
}

func (h *provisioningLifecycleRPC) WrapProvisioningCredentialDEK(_ context.Context, req *cryptographypb.WrapProvisioningCredentialDEKRequest, _ ...grpc.CallOption) (*cryptographypb.WrapProvisioningCredentialDEKResponse, error) {
	if h.pending[req.GetCredentialRef()] != req.GetProvisioningHandle() ||
		req.GetOperationId() == "" || len(req.GetDek()) != credentialEnvelopeV1DEKSize {
		return nil, status.Error(codes.FailedPrecondition, "provisioning attempt rejected")
	}
	return h.wrap(req.GetCredentialRef(), req.GetDek())
}

func (h *provisioningLifecycleRPC) ActivateCredentialProvisioning(_ context.Context, req *cryptographypb.ActivateCredentialProvisioningRequest, _ ...grpc.CallOption) (*cryptographypb.ActivateCredentialProvisioningResponse, error) {
	ref := req.GetCredentialRef()
	if h.pending[ref] != req.GetProvisioningHandle() {
		return nil, status.Error(codes.FailedPrecondition, "provisioning attempt rejected")
	}
	if h.payload == nil { return nil, status.Error(codes.FailedPrecondition, "payload verifier unavailable") }
	payload, err := h.payload(ref)
	if err != nil { return nil, status.Error(codes.FailedPrecondition, "credential payload missing") }
	if _, err := ParseCredentialEnvelopeV1(payload); err != nil {
		return nil, status.Error(codes.FailedPrecondition, "credential envelope invalid")
	}
	h.active[ref] = true
	delete(h.pending, ref)
	return &cryptographypb.ActivateCredentialProvisioningResponse{}, nil
}

func (h *provisioningLifecycleRPC) UnwrapCredentialDEK(_ context.Context, req *cryptographypb.UnwrapCredentialDEKRequest, _ ...grpc.CallOption) (*cryptographypb.UnwrapCredentialDEKResponse, error) {
	ref := req.GetCredentialRef()
	if !h.active[ref] { return nil, status.Error(codes.PermissionDenied, "credential is not active") }
	block, err := aes.NewCipher(h.kek)
	if err != nil { return nil, status.Error(codes.Internal, "KEK unavailable") }
	aead, err := cipher.NewGCM(block)
	if err != nil { return nil, status.Error(codes.Internal, "KEK unavailable") }
	dek, err := aead.Open(nil, req.GetWrappingNonce(), req.GetWrappedDek(), []byte("PRIDE-HOST-KEK:"+ref))
	if err != nil { return nil, status.Error(codes.DataLoss, "wrapped DEK authentication failed") }
	return &cryptographypb.UnwrapCredentialDEKResponse{Dek: dek}, nil
}

func (h *provisioningLifecycleRPC) WrapCredentialDEK(_ context.Context, req *cryptographypb.WrapCredentialDEKRequest, _ ...grpc.CallOption) (*cryptographypb.WrapCredentialDEKResponse, error) {
	if !h.active[req.GetCredentialRef()] { return nil, status.Error(codes.PermissionDenied, "credential is not active") }
	wrapped, err := h.wrap(req.GetCredentialRef(), req.GetDek())
	if err != nil { return nil, status.Error(codes.Internal, "wrap failed") }
	return &cryptographypb.WrapCredentialDEKResponse{
		KeyId: wrapped.GetKeyId(), WrappingNonce: wrapped.GetWrappingNonce(), WrappedDek: wrapped.GetWrappedDek(),
	}, nil
}

func (h *provisioningLifecycleRPC) RevokeCredential(_ context.Context, req *cryptographypb.RevokeCredentialRequest, _ ...grpc.CallOption) (*cryptographypb.RevokeCredentialResponse, error) {
	ref := req.GetCredentialRef()
	if !h.active[ref] { return nil, status.Error(codes.NotFound, "credential is not active") }
	// Host lifecycle ordering: withdraw the authorization grant before deleting
	// the Module-owned encrypted payload. Failed deletion leaves authorization
	// withdrawn and can be retried by Host reconciliation.
	delete(h.active, ref)
	if h.delete == nil { return nil, status.Error(codes.Unavailable, "payload deleter unavailable") }
	if err := h.delete(ref); err != nil { return nil, status.Error(codes.Unavailable, "payload deletion failed") }
	return &cryptographypb.RevokeCredentialResponse{}, nil
}

func TestHostCredentialProvisioningPersistsResolvesAfterRestartAndRevokes(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "credential-lifecycle.db")
	dsn := "file:" + filepath.ToSlash(dbPath)

	hostRPC := newProvisioningLifecycleRPC()
	host := &HostKeyProvider{client: hostRPC}

	openRuntime := func() (*SQLiteStore, *Service, *Resolver) {
		t.Helper()
		raw, err := NewSQLiteStore(ctx, dsn)
		if err != nil { t.Fatalf("open credential SQLite store: %v", err) }
		encryptor, err := NewEnvelopeV1Encryptor(host)
		if err != nil { _ = raw.Close(); t.Fatalf("create Envelope v1 encryptor: %v", err) }
		encrypted := NewEnvelopeEncryptedStore(raw, encryptor)
		service := NewService(encrypted)
		return raw, service, NewResolver(service)
	}

	raw, _, _ := openRuntime()
	hostRPC.payload = func(ref string) ([]byte, error) {
		payload, err := raw.Get(ctx, ref)
		if err != nil { return nil, err }
		return payload.Value, nil
	}
	provisioner, err := NewCredentialProvisioningService(host, NewEnvelopeEncryptedStore(raw, mustEnvelopeEncryptor(t, host)), 5*time.Minute)
	if err != nil { _ = raw.Close(); t.Fatalf("create provisioning service: %v", err) }
	ref, err := provisioner.Create(ctx, []byte("provider-secret-e2e"))
	if err != nil { _ = raw.Close(); t.Fatalf("provision credential: %v", err) }
	if ref != hostRPC.nextRef || !hostRPC.active[ref] {
		_ = raw.Close()
		t.Fatalf("Host did not activate issued reference: ref=%q active=%v", ref, hostRPC.active[ref])
	}
	stored, err := raw.Get(ctx, ref)
	if err != nil { _ = raw.Close(); t.Fatalf("read persisted payload: %v", err) }
	if bytes.Contains(stored.Value, []byte("provider-secret-e2e")) {
		_ = raw.Close()
		t.Fatal("SQLite persisted provider secret in plaintext")
	}
	if _, err := ParseCredentialEnvelopeV1(stored.Value); err != nil {
		_ = raw.Close()
		t.Fatalf("persisted payload is not Envelope v1: %v", err)
	}
	if err := raw.Close(); err != nil { t.Fatalf("close SQLite for restart: %v", err) }

	// Reopen the same durable database and resolve through the production
	// credential Service/Resolver path. The Host grant remains authoritative.
	rawAfterRestart, serviceAfterRestart, resolverAfterRestart := openRuntime()
	defer rawAfterRestart.Close()
	hostRPC.payload = func(ref string) ([]byte, error) {
		payload, err := rawAfterRestart.Get(ctx, ref)
		if err != nil { return nil, err }
		return payload.Value, nil
	}
	hostRPC.delete = func(ref string) error {
		return serviceAfterRestart.DeleteIdempotent(ctx, ref)
	}
	resolved, err := resolverAfterRestart.Resolve(ctx, ref)
	if err != nil { t.Fatalf("resolve credential after restart: %v", err) }
	if !bytes.Equal(resolved, []byte("provider-secret-e2e")) {
		t.Fatal("resolved provider credential differs from provisioned secret")
	}
	clear(resolved)

	// Revoke is Host-authoritative. The fake Host withdraws its grant first,
	// then invokes the Module-owned idempotent payload deletion contract.
	if err := serviceAfterRestart.DeleteIdempotent(ctx, "cred_missing_noop"); !errors.Is(err, nil) {
		t.Fatalf("idempotent deletion of absent payload: %v", err)
	}
	if err := provisioner.RevokeCredential(ctx, ref); err != nil {
		t.Fatalf("Host credential revocation: %v", err)
	}
	if hostRPC.active[ref] {
		t.Fatal("Host authorization grant remained active after revocation")
	}
	if _, err := rawAfterRestart.Get(ctx, ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("payload after Host revocation: err=%v, want ErrNotFound", err)
	}
	if _, err := resolverAfterRestart.Resolve(ctx, ref); err == nil {
		t.Fatal("revoked credential unexpectedly resolved")
	}
}

// Keep construction errors explicit at call sites without hiding the original
// test failure behind a nil encryptor.
func mustEnvelopeEncryptor(t *testing.T, keys EnvelopeKeyProvider) *EnvelopeV1Encryptor {
	t.Helper()
	encryptor, err := NewEnvelopeV1Encryptor(keys)
	if err != nil { t.Fatal(fmt.Errorf("create Envelope v1 encryptor: %w", err)) }
	return encryptor
}

var _ = os.ErrNotExist
