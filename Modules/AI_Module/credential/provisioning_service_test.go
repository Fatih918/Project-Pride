package credential

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

type provisioningHostStub struct {
	session CredentialProvisioningSession
	beginErr error
	activateErr error
	beginCalls int
	activateCalls int
	activatedRef string
	activatedHandle string
}

func (h *provisioningHostStub) BeginCredentialProvisioning(_ context.Context, ttl time.Duration) (CredentialProvisioningSession, error) {
	h.beginCalls++
	if h.beginErr != nil { return CredentialProvisioningSession{}, h.beginErr }
	if ttl != DefaultCredentialProvisioningTTL { return CredentialProvisioningSession{}, errors.New("unexpected provisioning TTL") }
	return h.session, nil
}
func (h *provisioningHostStub) ActivateCredentialProvisioning(_ context.Context, ref, handle string) error {
	h.activateCalls++
	h.activatedRef, h.activatedHandle = ref, handle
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

func TestCredentialProvisioningServiceRunsHostOwnedLifecycle(t *testing.T) {
	host := &provisioningHostStub{session: CredentialProvisioningSession{
		CredentialRef: "cred_host_issued", Handle: "one-time-handle", ExpiresAt: time.Now().Add(time.Minute),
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
		CredentialRef: "cred_host_issued", Handle: "handle", ExpiresAt: time.Now().Add(time.Minute),
	}}
	payload := &provisioningPayloadStub{err: storeErr}
	service, _ := NewCredentialProvisioningService(host, payload, DefaultCredentialProvisioningTTL)
	_, err := service.Create(context.Background(), []byte("secret"))
	if !errors.Is(err, storeErr) { t.Fatalf("error = %v", err) }
	if host.activateCalls != 0 { t.Fatal("Host activated credential without a durable payload") }
}

func TestCredentialProvisioningServiceReportsUncertainActivationReference(t *testing.T) {
	activationErr := errors.New("connection lost after request")
	host := &provisioningHostStub{session: CredentialProvisioningSession{
		CredentialRef: "cred_host_issued", Handle: "handle", ExpiresAt: time.Now().Add(time.Minute),
	}, activateErr: activationErr}
	payload := &provisioningPayloadStub{}
	service, _ := NewCredentialProvisioningService(host, payload, DefaultCredentialProvisioningTTL)
	ref, err := service.Create(context.Background(), []byte("secret"))
	if !errors.Is(err, activationErr) { t.Fatalf("error = %v", err) }
	if ref != "cred_host_issued" { t.Fatalf("uncertain activation reference = %q", ref) }
}

func TestCredentialProvisioningServiceRejectsInvalidHostSession(t *testing.T) {
	host := &provisioningHostStub{session: CredentialProvisioningSession{CredentialRef: "cred_missing_handle", ExpiresAt: time.Now().Add(time.Minute)}}
	payload := &provisioningPayloadStub{}
	service, _ := NewCredentialProvisioningService(host, payload, DefaultCredentialProvisioningTTL)
	if _, err := service.Create(context.Background(), []byte("secret")); !errors.Is(err, ErrInvalidCredentialProvisioningSession) {
		t.Fatalf("error = %v", err)
	}
	if payload.calls != 0 || host.activateCalls != 0 { t.Fatal("invalid Host session reached payload storage or activation") }
}
