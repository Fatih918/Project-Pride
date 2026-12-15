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
	revoked   map[string]bool
	activationResponseLost bool
}

func newProvisioningLifecycleRPC() *provisioningLifecycleRPC {
	return &provisioningLifecycleRPC{
		kek:     bytes.Repeat([]byte{0x6d}, 32),
		pending: make(map[string]string),
		active:  make(map[string]bool),
		revoked: make(map[string]bool),
		activationResponseLost: true,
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
		State: cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_PENDING,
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
	if h.activationResponseLost {
		h.activationResponseLost=false
		return nil,status.Error(codes.Unavailable,"simulated lost activation response after Host commit")
	}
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

func (h *provisioningLifecycleRPC) GetCredentialProvisioningStatus(_ context.Context, req *cryptographypb.GetCredentialProvisioningStatusRequest, _ ...grpc.CallOption) (*cryptographypb.GetCredentialProvisioningStatusResponse,error) {
	ref:=req.GetCredentialRef()
	switch {
	case h.active[ref]:
		return &cryptographypb.GetCredentialProvisioningStatusResponse{State:cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_ACTIVE},nil
	case h.pending[ref]!="":
		return &cryptographypb.GetCredentialProvisioningStatusResponse{State:cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_PENDING},nil
	case h.revoked[ref]:
		return &cryptographypb.GetCredentialProvisioningStatusResponse{State:cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_REVOKED},nil
	default:
		return nil,status.Error(codes.NotFound,"credential not found")
	}
}

func (h *provisioningLifecycleRPC) RevokeCredential(_ context.Context, req *cryptographypb.RevokeCredentialRequest, _ ...grpc.CallOption) (*cryptographypb.RevokeCredentialResponse, error) {
	ref := req.GetCredentialRef()
	if h.revoked[ref] { return &cryptographypb.RevokeCredentialResponse{},nil }
	if !h.active[ref] && h.pending[ref]=="" { return nil,status.Error(codes.NotFound,"credential not found") }
	// Host lifecycle ordering: withdraw authorization before deleting payload.
	delete(h.active,ref)
	delete(h.pending,ref)
	if h.delete!=nil {
		if err:=h.delete(ref); err!=nil && !errors.Is(err,ErrNotFound) { return nil,status.Error(codes.Unavailable,"payload deletion failed") }
	}
	h.revoked[ref]=true
	return &cryptographypb.RevokeCredentialResponse{},nil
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
	journal, err := NewSQLiteProvisioningJournal(ctx, dsn)
	if err != nil { _ = raw.Close(); t.Fatalf("open provisioning journal: %v",err) }
	provisioner, err := NewCredentialProvisioningServiceWithJournal(host, NewEnvelopeEncryptedStore(raw, mustEnvelopeEncryptor(t, host)), journal, 5*time.Minute)
	if err != nil { _ = raw.Close(); t.Fatalf("create provisioning service: %v", err) }
	ref, err := provisioner.Create(ctx, []byte("provider-secret-e2e"))
	if err != nil { _ = journal.Close(); _ = raw.Close(); t.Fatalf("provision credential: %v", err) }
	incomplete,err:=journal.Incomplete(ctx)
	if err!=nil || len(incomplete)!=0 { _ = journal.Close(); _ = raw.Close(); t.Fatalf("successful provisioning left journal records: %v (%v)",incomplete,err) }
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
	if err := journal.Close(); err != nil { t.Fatalf("close journal for restart: %v",err) }

	// Reopen the same durable database and resolve through the production
	// credential Service/Resolver path. The Host grant remains authoritative.
	rawAfterRestart, serviceAfterRestart, resolverAfterRestart := openRuntime()
	defer rawAfterRestart.Close()
	journalAfterRestart,err:=NewSQLiteProvisioningJournal(ctx,dsn)
	if err!=nil{t.Fatalf("reopen provisioning journal: %v",err)}
	defer journalAfterRestart.Close()
	provisionerAfterRestart,err:=NewCredentialProvisioningServiceWithJournal(host,NewEnvelopeEncryptedStore(rawAfterRestart,mustEnvelopeEncryptor(t,host)),journalAfterRestart,5*time.Minute)
	if err!=nil{t.Fatalf("recreate provisioning service: %v",err)}
	hostRPC.payload = func(ref string) ([]byte, error) {
		payload, err := rawAfterRestart.Get(ctx, ref)
		if err != nil { return nil, err }
		return payload.Value, nil
	}
	hostRPC.delete = func(ref string) error {
		return serviceAfterRestart.DeleteIdempotent(ctx, ref)
	}
	// Simulate process death after Host committed activation but before the
	// Module removed its journal row. Recovery must trust Host status, verify
	// the ciphertext envelope, and retain the usable credential.
	if err:=journalAfterRestart.RecordPending(ctx,ref);err!=nil{t.Fatal(err)}
	if err:=journalAfterRestart.MarkPayloadPersisted(ctx,ref);err!=nil{t.Fatal(err)}
	if err:=provisionerAfterRestart.Recover(ctx);err!=nil{t.Fatalf("recover active provisioning after restart: %v",err)}
	incomplete,err=journalAfterRestart.Incomplete(ctx)
	if err!=nil || len(incomplete)!=0{t.Fatalf("active recovery left journal records: %v (%v)",incomplete,err)}

	// A process can also exit after journaling Host Begin but before payload
	// persistence. Startup must revoke the pending Host record and clear it.
	pendingRef:="cred_pending_after_crash"
	hostRPC.pending[pendingRef]="transient-handle-not-journaled"
	if err:=journalAfterRestart.RecordPending(ctx,pendingRef);err!=nil{t.Fatal(err)}
	if err:=provisionerAfterRestart.Recover(ctx);err!=nil{t.Fatalf("recover pending provisioning after restart: %v",err)}
	if !hostRPC.revoked[pendingRef] || hostRPC.pending[pendingRef]!=""{
		t.Fatal("pending Host provisioning was not revoked during recovery")
	}

	// Also cover the crash window after ciphertext persistence but before Host
	// activation: Host revocation must remove the Module-owned payload.
	pendingWithPayload:="cred_pending_payload_after_crash"
	hostRPC.pending[pendingWithPayload]="another-transient-handle"
	if err:=rawAfterRestart.SetIfAbsent(ctx,Credential{Ref:pendingWithPayload,Value:[]byte("opaque-ciphertext")});err!=nil{t.Fatal(err)}
	if err:=journalAfterRestart.RecordPending(ctx,pendingWithPayload);err!=nil{t.Fatal(err)}
	if err:=journalAfterRestart.MarkPayloadPersisted(ctx,pendingWithPayload);err!=nil{t.Fatal(err)}
	if err:=provisionerAfterRestart.Recover(ctx);err!=nil{t.Fatalf("recover persisted pending payload: %v",err)}
	if _,err:=rawAfterRestart.Get(ctx,pendingWithPayload);!errors.Is(err,ErrNotFound){t.Fatalf("pending payload after recovery: %v",err)}
	incomplete,err=journalAfterRestart.Incomplete(ctx)
	if err!=nil || len(incomplete)!=0{t.Fatalf("pending recovery left journal records: %v (%v)",incomplete,err)}

	resolved, err := resolverAfterRestart.Resolve(ctx, ref)
	if err != nil { t.Fatalf("resolve credential after restart: %v", err) }
	if !bytes.Equal(resolved, []byte("provider-secret-e2e")) {
		t.Fatal("resolved provider credential differs from provisioned secret")
	}
	clear(resolved)

	// Revoke is Host-authoritative. The fake Host withdraws its grant first,
	// then invokes the Module-owned idempotent payload deletion contract.
	if err := provisionerAfterRestart.RevokeCredential(ctx, ref); err != nil {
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

