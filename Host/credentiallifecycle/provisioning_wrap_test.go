package credentiallifecycle

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"pride-host/credentialledger"
)

func TestExecuteProvisioningWrapSerializesAndBindsOperation(t *testing.T) {
	f := newFixture(t)
	f.createPending(t)
	fingerprint := sha256.Sum256([]byte("request"))
	calls := 0
	execute := func() error { calls++; return nil }
	args := []any{f.key.InstallationID, f.key.WorkloadID, f.key.Purpose, f.key.CredentialRef, f.handle, "operation-1", fingerprint, execute}
	if err := f.coordinator.ExecuteProvisioningWrap(context.Background(), args[0].(string), args[1].(string), args[2].(uint32), args[3].(string), args[4].(string), args[5].(string), args[6].([32]byte), args[7].(func() error)); err != nil {
		t.Fatal(err)
	}
	if err := f.coordinator.ExecuteProvisioningWrap(context.Background(), f.key.InstallationID, f.key.WorkloadID, f.key.Purpose, f.key.CredentialRef, f.handle, "operation-1", fingerprint, execute); err != nil {
		t.Fatalf("identical retry rejected: %v", err)
	}
	if calls != 2 { t.Fatalf("callback calls=%d, want 2", calls) }
	if err := f.coordinator.ExecuteProvisioningWrap(context.Background(), f.key.InstallationID, f.key.WorkloadID, f.key.Purpose, f.key.CredentialRef, f.handle, "operation-2", fingerprint, execute); !errors.Is(err, credentialledger.ErrInvalidProvisioningAttempt) {
		t.Fatalf("different operation ID accepted: %v", err)
	}
	if calls != 2 { t.Fatalf("callback ran after operation conflict: %d", calls) }
	if err := f.coordinator.Activate(context.Background(), f.key, f.handle); err != nil { t.Fatal(err) }
	if err := f.coordinator.ExecuteProvisioningWrap(context.Background(), f.key.InstallationID, f.key.WorkloadID, f.key.Purpose, f.key.CredentialRef, f.handle, "operation-1", fingerprint, execute); !errors.Is(err, credentialledger.ErrInvalidProvisioningAttempt) {
		t.Fatalf("active record accepted provisioning wrap: %v", err)
	}
	if calls != 2 { t.Fatalf("callback ran after activation: %d", calls) }
}

func TestExecuteProvisioningWrapRejectsExpiredHandle(t *testing.T) {
	f := newFixture(t)
	session, err := f.coordinator.BeginProvisioning(context.Background(), f.key, time.Millisecond)
	if err != nil { t.Fatal(err) }
	time.Sleep(5*time.Millisecond)
	fingerprint := sha256.Sum256([]byte("request"))
	called := false
	err = f.coordinator.ExecuteProvisioningWrap(context.Background(), f.key.InstallationID, f.key.WorkloadID, f.key.Purpose, f.key.CredentialRef, session.Handle, "operation", fingerprint, func() error { called = true; return nil })
	if !errors.Is(err, credentialledger.ErrProvisioningAttemptExpired) { t.Fatalf("expired handle error=%v", err) }
	if called { t.Fatal("wrap callback ran for expired attempt") }
}
