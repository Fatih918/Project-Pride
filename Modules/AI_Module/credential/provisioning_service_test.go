package credential

import (
	cryptographypb "pride-ai-module/pride/cryptography/v1"
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

type provisioningHostStub struct {
	session CredentialProvisioningSession
	beginErr error
	beginCalls int
	lastRequestID string
	activateErr error
	activateErrors []error
	activateCalls int
	activatedRef string
	activatedHandle string
	revokeErr error
	revokeCalls int
	revokedRef string
	status CredentialProvisioningState
	statusErr error
	statusCalls int
}

func (h *provisioningHostStub) BeginCredentialProvisioning(_ context.Context, ttl time.Duration, requestID string) (CredentialProvisioningSession,error) {
	h.beginCalls++
	h.lastRequestID=requestID
	if h.beginErr!=nil{err:=h.beginErr;h.beginErr=nil;return CredentialProvisioningSession{},err}
	if ttl!=DefaultCredentialProvisioningTTL{return CredentialProvisioningSession{},errors.New("unexpected provisioning TTL")}
	return h.session,nil
}

func (h *provisioningHostStub) RevokeCredential(_ context.Context, ref string) error {
	h.revokeCalls++
	h.revokedRef = ref
	if h.revokeErr==nil { h.status=CredentialProvisioningRevoked }
	return h.revokeErr
}
func (h *provisioningHostStub) GetCredentialProvisioningStatus(_ context.Context, _ string) (CredentialProvisioningState,error) {
	h.statusCalls++
	if h.statusErr!=nil{return "",h.statusErr}
	if h.status==""{return CredentialProvisioningPending,nil}
	return h.status,nil
}
func (h *provisioningHostStub) ActivateCredentialProvisioning(_ context.Context, ref, handle string) error {
	h.activateCalls++
	h.activatedRef, h.activatedHandle = ref, handle
	if len(h.activateErrors) > 0 {
		err := h.activateErrors[0]
		h.activateErrors = h.activateErrors[1:]
		return err
	}
	return h.activateErr
}

type provisioningPayloadStub struct {
	err error
	calls int
	ref, handle, operationID string
	secret, dek []byte
}
func (s *provisioningPayloadStub) CreateForProvisioning(_ context.Context, ref string, secret, dek []byte, handle, operationID string) error {
	s.calls++
	s.ref, s.handle, s.operationID = ref, handle, operationID
	s.secret, s.dek = append([]byte(nil), secret...), append([]byte(nil), dek...)
	return s.err
}
func (s *provisioningPayloadStub) VerifyPayload(_ context.Context, ref string) error {
	if s.ref!="" && s.ref!=ref{return ErrNotFound}
	return nil
}

func TestCredentialProvisioningServiceRunsHostOwnedLifecycle(t *testing.T) {
	host := &provisioningHostStub{session: CredentialProvisioningSession{
		CredentialRef: "cred_host_issued", State: CredentialProvisioningPending, Handle: "one-time-handle", ExpiresAt: time.Now().Add(time.Minute),
	}}
	payload := &provisioningPayloadStub{}
	service, err := NewCredentialProvisioningService(host, payload, DefaultCredentialProvisioningTTL)
	if err != nil { t.Fatal(err) }
	service.random = bytes.NewReader(bytes.Repeat([]byte{0x5a}, credentialEnvelopeV1DEKSize))

	ref, err := service.Create(context.Background(), []byte("provider-secret"))
	if err != nil { t.Fatal(err) }
	if ref != "cred_host_issued" { t.Fatalf("reference = %q", ref) }
	if host.beginCalls != 1 || payload.calls != 1 || host.activateCalls != 1 {
		t.Fatalf("call sequence counts begin/store/activate = %d/%d/%d", host.beginCalls, payload.calls, host.activateCalls)
	}
	if payload.ref != ref || payload.handle != "one-time-handle" || payload.operationID == "" || len(payload.dek) != 32 {
		t.Fatalf("unexpected payload provisioning identity: %#v", payload)
	}
	if host.activatedRef != ref || host.activatedHandle != payload.handle {
		t.Fatalf("activation did not use exact Host-issued identity")
	}
	if !bytes.Equal(payload.secret, []byte("provider-secret")) { t.Fatal("payload secret changed") }
}

func TestCredentialProvisioningServiceDoesNotActivateAfterStoreFailure(t *testing.T) {
	storeErr := errors.New("disk unavailable")
	host := &provisioningHostStub{session: CredentialProvisioningSession{
		CredentialRef: "cred_host_issued", State: CredentialProvisioningPending, Handle: "handle", ExpiresAt: time.Now().Add(time.Minute),
	}}
	payload := &provisioningPayloadStub{err: storeErr}
	service, _ := NewCredentialProvisioningService(host, payload, DefaultCredentialProvisioningTTL)
	_, err := service.Create(context.Background(), []byte("secret"))
	if !errors.Is(err, storeErr) { t.Fatalf("error = %v", err) }
	if host.activateCalls != 0 { t.Fatal("Host activated credential without a durable payload") }
}

func TestCredentialProvisioningServiceResolvesUncertainActivationFromHostStatus(t *testing.T) {
	host := &provisioningHostStub{
		session: CredentialProvisioningSession{
			CredentialRef: "cred_host_retry", State: CredentialProvisioningPending, Handle: "retry-handle", ExpiresAt: time.Now().Add(time.Minute),
		},
		activateErr: errors.New("response lost after Host commit"),
		status: CredentialProvisioningActive,
	}
	payload := &provisioningPayloadStub{}
	service, _ := NewCredentialProvisioningService(host, payload, DefaultCredentialProvisioningTTL)
	ref, err := service.Create(context.Background(), []byte("secret"))
	if err != nil { t.Fatal(err) }
	if ref != "cred_host_retry" || host.activateCalls != 1 || host.statusCalls != 1 {
		t.Fatalf("ref/activate/status calls = %q/%d/%d", ref, host.activateCalls,host.statusCalls)
	}
}

func TestCredentialProvisioningServiceReportsUncertainActivationReference(t *testing.T) {
	activationErr := errors.New("connection lost after request")
	host := &provisioningHostStub{session: CredentialProvisioningSession{
		CredentialRef: "cred_host_issued", State: CredentialProvisioningPending, Handle: "handle", ExpiresAt: time.Now().Add(time.Minute),
	}, activateErr: activationErr}
	payload := &provisioningPayloadStub{}
	service, _ := NewCredentialProvisioningService(host, payload, DefaultCredentialProvisioningTTL)
	ref, err := service.Create(context.Background(), []byte("secret"))
	if !errors.Is(err, activationErr) { t.Fatalf("error = %v", err) }
	if ref != "cred_host_issued" { t.Fatalf("uncertain activation reference = %q", ref) }
}

func TestCredentialProvisioningServiceRejectsInvalidHostSession(t *testing.T) {
	host := &provisioningHostStub{session: CredentialProvisioningSession{CredentialRef: "cred_missing_handle", State: CredentialProvisioningPending, ExpiresAt: time.Now().Add(time.Minute)}}
	payload := &provisioningPayloadStub{}
	service, _ := NewCredentialProvisioningService(host, payload, DefaultCredentialProvisioningTTL)
	ref, err := service.Create(context.Background(), []byte("secret"))
	if !errors.Is(err, ErrInvalidCredentialProvisioningSession) {
		t.Fatalf("error = %v", err)
	}
	if ref != "cred_missing_handle" {
		t.Fatalf("invalid-session cleanup reference = %q, want Host-issued reference", ref)
	}
	if payload.calls != 0 || host.activateCalls != 0 { t.Fatal("invalid Host session reached payload storage or activation") }
}

func TestCredentialProvisioningServiceEndToEndWithHostKeyProviderAndEncryptedStore(t *testing.T) {
	expires := time.Now().Add(5 * time.Minute)
	rpc := &fakeCredentialKeyRPC{
		beginResponse: &cryptographypb.BeginCredentialProvisioningResponse{
			CredentialRef: "cred_host_e2e",
			ProvisioningHandle: "host-issued-handle",
			ExpiresAtUnixMs: expires.UnixMilli(),
			State: cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_PENDING,
		},
		provisioningResponse: &cryptographypb.WrapProvisioningCredentialDEKResponse{
			KeyId: "host-key-1",
			WrappingNonce: bytes.Repeat([]byte{0x11}, credentialEnvelopeV1NonceSize),
			WrappedDek: bytes.Repeat([]byte{0x22}, credentialEnvelopeV1WrappedDEKSize),
		},
		activateResponse: &cryptographypb.ActivateCredentialProvisioningResponse{},
	}
	host := &HostKeyProvider{client: rpc}
	encryptor, err := NewEnvelopeV1Encryptor(host)
	if err != nil { t.Fatal(err) }
	raw := NewMemoryStore()
	encrypted := NewEnvelopeEncryptedStore(raw, encryptor)
	service, err := NewCredentialProvisioningService(host, encrypted, 5*time.Minute)
	if err != nil { t.Fatal(err) }
	service.random = bytes.NewReader(bytes.Repeat([]byte{0x33}, credentialEnvelopeV1DEKSize))

	ref, err := service.Create(context.Background(), []byte("provider-secret"))
	if err != nil { t.Fatal(err) }
	if ref != "cred_host_e2e" { t.Fatalf("reference = %q", ref) }
	if rpc.beginRequest == nil || rpc.provisioningRequest == nil || rpc.activateRequest == nil {
		t.Fatal("provisioning did not call Begin, WrapProvisioning, and Activate")
	}
	if rpc.provisioningRequest.GetCredentialRef() != ref || rpc.provisioningRequest.GetProvisioningHandle() != "host-issued-handle" {
		t.Fatalf("provisioning wrap did not use Host-issued identity: %#v", rpc.provisioningRequest)
	}
	stored, err := raw.Get(context.Background(), ref)
	if err != nil { t.Fatal(err) }
	parsed, err := ParseCredentialEnvelopeV1(stored.Value)
	if err != nil { t.Fatal(err) }
	if parsed.KeyID != "host-key-1" { t.Fatalf("stored key ID = %q", parsed.KeyID) }
	if rpc.activateRequest.GetCredentialRef() != ref || rpc.activateRequest.GetProvisioningHandle() != "host-issued-handle" {
		t.Fatal("activation did not use the same Host-issued reference and handle")
	}
}


func TestCredentialProvisioningServiceDelegatesRevocationToHost(t *testing.T) {
	host := &provisioningHostStub{}
	service, err := NewCredentialProvisioningService(host, &provisioningPayloadStub{}, DefaultCredentialProvisioningTTL)
	if err != nil { t.Fatal(err) }
	if err := service.RevokeCredential(context.Background(), "cred_host_owned"); err != nil {
		t.Fatal(err)
	}
	if host.revokeCalls != 1 || host.revokedRef != "cred_host_owned" {
		t.Fatalf("Host revoke calls/ref = %d/%q", host.revokeCalls, host.revokedRef)
	}
}

func TestCredentialProvisioningServiceRecoversLostBeginResponseAfterRestart(t *testing.T){
	ctx:=context.Background()
	dsn:="file:"+filepath.ToSlash(filepath.Join(t.TempDir(),"begin-recovery.db"))
	journal,err:=NewSQLiteProvisioningJournal(ctx,dsn);if err!=nil{t.Fatal(err)}
	host:=&provisioningHostStub{
		beginErr:errors.New("Host committed Begin but response was lost"),
		session:CredentialProvisioningSession{
			CredentialRef:"cred_begin_lost_response",
			State:CredentialProvisioningPending,
			Handle:"rotated-after-retry",
			ExpiresAt:time.Now().Add(time.Minute),
		},
	}
	payload:=&provisioningPayloadStub{}
	service,err:=NewCredentialProvisioningServiceWithJournal(host,payload,journal,DefaultCredentialProvisioningTTL)
	if err!=nil{t.Fatal(err)}
	if _,err:=service.Create(ctx,[]byte("secret"));err==nil{t.Fatal("expected simulated Begin transport failure")}
	records,err:=journal.Incomplete(ctx);if err!=nil{t.Fatal(err)}
	if len(records)!=1 || records[0].Phase!=ProvisioningPhaseBeginIntent || records[0].CredentialRef!=""{
		t.Fatalf("journal did not retain unresolved Begin intent: %#v",records)
	}
	requestID:=records[0].RequestID
	if err:=journal.Close();err!=nil{t.Fatal(err)}

	reopened,err:=NewSQLiteProvisioningJournal(ctx,dsn);if err!=nil{t.Fatal(err)}
	defer reopened.Close()
	restarted,err:=NewCredentialProvisioningServiceWithJournal(host,payload,reopened,DefaultCredentialProvisioningTTL)
	if err!=nil{t.Fatal(err)}
	if err:=restarted.Recover(ctx);err!=nil{t.Fatalf("recover lost Begin response: %v",err)}
	if host.beginCalls!=2 || host.lastRequestID!=requestID{
		t.Fatalf("Begin retry calls/request ID = %d/%q, want 2/%q",host.beginCalls,host.lastRequestID,requestID)
	}
	if host.revokedRef!="cred_begin_lost_response" || host.status!=CredentialProvisioningRevoked{
		t.Fatalf("unresolved Host Begin was not safely revoked: ref=%q state=%q",host.revokedRef,host.status)
	}
	records,err=reopened.Incomplete(ctx)
	if err!=nil || len(records)!=0{t.Fatalf("recovery journal not cleared: %#v (%v)",records,err)}
}
