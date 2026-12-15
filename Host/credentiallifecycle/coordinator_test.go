package credentiallifecycle

import (
	"context"
		"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pride-host/authorization"
	"pride-host/credentialkeys"
	"pride-host/credentialledger"
)

type testDeleter struct {
	ledger     credentialledger.Store
	authorizer *authorization.Authorizer
	fail       bool
	calls      int
}

func (d *testDeleter) DeleteCredential(ctx context.Context, key credentialledger.Key) error {
	d.calls++
	record, err := d.ledger.Get(ctx, key)
	if err != nil {
		return err
	}
	if record.State != credentialledger.StateRevoking {
		return errors.New("payload deletion attempted before durable revoking state")
	}
	if d.authorizer != nil {
		err := d.authorizer.Authorize(ctx, credentialkeys.Principal{
			RegistrationID: "registration-1",
			InstallationID: key.InstallationID,
			WorkloadID: key.WorkloadID,
		}, key.Purpose, key.CredentialRef)
		if !errors.Is(err, authorization.ErrNotAuthorized) {
			return errors.New("payload deletion attempted before authorization withdrawal")
		}
	}
	if d.fail {
		return errors.New("simulated payload deletion failure")
	}
	return nil
}

type testVerifier struct {
	err error
	calls int
}

func (v *testVerifier) VerifyCredential(ctx context.Context, key credentialledger.Key) error {
	v.calls++
	if err := ctx.Err(); err != nil { return err }
	return v.err
}

type fixture struct {
	ledger      *credentialledger.SQLiteStore
	authorizer  *authorization.Authorizer
	deleter     *testDeleter
	verifier    *testVerifier
	coordinator *Coordinator
	key         credentialledger.Key
	handle      string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ledger, err := credentialledger.OpenSQLite(filepath.Join(dir, "credentials.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ledger.Close() })

	auth := authorization.NewAuthorizer()
	deleter := &testDeleter{ledger: ledger, authorizer: auth}
	verifier := &testVerifier{}
	coordinator, err := New(ledger, auth, deleter, verifier)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{
		ledger: ledger, authorizer: auth, deleter: deleter, verifier: verifier, coordinator: coordinator,
		key: credentialledger.Key{
			InstallationID: "installation-1",
			WorkloadID: "ai-module",
			Purpose: credentialkeys.PurposeAICredentialStorage,
			CredentialRef: "cred_test_1",
		},
	}
}

func (f *fixture) createPending(t *testing.T) {
	t.Helper()
	session, err := f.coordinator.BeginProvisioning(context.Background(), f.key, time.Minute)
	if err != nil { t.Fatal(err) }
	f.handle = session.Handle
}

func (f *fixture) requireDenied(t *testing.T) {
	t.Helper()
	err := f.authorizer.Authorize(context.Background(), credentialkeys.Principal{
		RegistrationID: "registration-1",
		InstallationID: f.key.InstallationID,
		WorkloadID: f.key.WorkloadID,
	}, f.key.Purpose, f.key.CredentialRef)
	if !errors.Is(err, authorization.ErrNotAuthorized) {
		t.Fatalf("expected authorization denial, got %v", err)
	}
}

func (f *fixture) requireAllowed(t *testing.T) {
	t.Helper()
	err := f.authorizer.Authorize(context.Background(), credentialkeys.Principal{
		RegistrationID: "registration-1",
		InstallationID: f.key.InstallationID,
		WorkloadID: f.key.WorkloadID,
	}, f.key.Purpose, f.key.CredentialRef)
	if err != nil {
		t.Fatalf("expected authorization, got %v", err)
	}
}

func TestActivatePublishesDurableActiveOwnership(t *testing.T) {
	f := newFixture(t)
	f.createPending(t)

	if err := f.coordinator.Activate(context.Background(), f.key, f.handle); err != nil {
		t.Fatal(err)
	}
	record, err := f.ledger.Get(context.Background(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != credentialledger.StateActive || record.Revision != 2 {
		t.Fatalf("unexpected active record: %+v", record)
	}
	f.requireAllowed(t)

	if err := f.coordinator.Activate(context.Background(), f.key, f.handle); err != nil {
		t.Fatal(err)
	}
}

func TestRevokeWithdrawsAuthorizationBeforePayloadDeletion(t *testing.T) {
	f := newFixture(t)
	f.createPending(t)
	if err := f.coordinator.Activate(context.Background(), f.key, f.handle); err != nil {
		t.Fatal(err)
	}

	if err := f.coordinator.Revoke(context.Background(), f.key); err != nil {
		t.Fatal(err)
	}
	f.requireDenied(t)
	record, err := f.ledger.Get(context.Background(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != credentialledger.StateRevoked || record.Revision != 4 {
		t.Fatalf("unexpected revoked record: %+v", record)
	}
	if f.deleter.calls != 1 {
		t.Fatalf("payload delete calls=%d, want 1", f.deleter.calls)
	}
}

func TestFailedPayloadDeletionRemainsRevokingAndDenied(t *testing.T) {
	f := newFixture(t)
	f.createPending(t)
	if err := f.coordinator.Activate(context.Background(), f.key, f.handle); err != nil {
		t.Fatal(err)
	}
	f.deleter.fail = true

	if err := f.coordinator.Revoke(context.Background(), f.key); err == nil {
		t.Fatal("expected payload deletion failure")
	}
	f.requireDenied(t)
	record, err := f.ledger.Get(context.Background(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != credentialledger.StateRevoking {
		t.Fatalf("state=%q, want revoking", record.State)
	}

	f.deleter.fail = false
	if err := f.coordinator.Revoke(context.Background(), f.key); err != nil {
		t.Fatal(err)
	}
	record, err = f.ledger.Get(context.Background(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != credentialledger.StateRevoked {
		t.Fatalf("state=%q, want revoked", record.State)
	}
	if f.deleter.calls != 2 {
		t.Fatalf("payload delete calls=%d, want 2", f.deleter.calls)
	}
}

func TestReconcileRebuildsActiveGrantsAndRecoversInterruptedRevocation(t *testing.T) {
	f := newFixture(t)
	f.createPending(t)
	active, err := f.ledger.Transition(context.Background(), f.key, credentialledger.StatePending, 1, credentialledger.StateActive)
	if err != nil {
		t.Fatal(err)
	}

	if err := f.coordinator.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.requireAllowed(t)

	if _, err := f.ledger.Transition(context.Background(), f.key, credentialledger.StateActive, active.Revision, credentialledger.StateRevoking); err != nil {
		t.Fatal(err)
	}
	if err := f.coordinator.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.requireDenied(t)
	record, err := f.ledger.Get(context.Background(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != credentialledger.StateRevoked {
		t.Fatalf("state=%q, want revoked", record.State)
	}
	if f.deleter.calls != 1 {
		t.Fatalf("payload delete calls=%d, want 1", f.deleter.calls)
	}
}

func TestReconcilePreservesPendingProvisioning(t *testing.T) {
	f := newFixture(t)
	f.createPending(t)

	if err := f.coordinator.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.requireDenied(t)
	record, err := f.ledger.Get(context.Background(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != credentialledger.StatePending || record.Revision != 1 {
		t.Fatalf("periodic reconcile changed in-flight provisioning: %+v", record)
	}
	if f.deleter.calls != 0 {
		t.Fatalf("periodic reconcile deleted pending payload %d times", f.deleter.calls)
	}
}

func TestRecoverStartupAbortsPendingProvisioning(t *testing.T) {
	f := newFixture(t)
	f.createPending(t)

	if err := f.coordinator.RecoverStartup(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.requireDenied(t)
	record, err := f.ledger.Get(context.Background(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != credentialledger.StateRevoked || record.Revision != 3 {
		t.Fatalf("unexpected startup recovery record: %+v", record)
	}
	if f.deleter.calls != 1 {
		t.Fatalf("payload delete calls=%d, want 1", f.deleter.calls)
	}
	if err := f.coordinator.validateProvisioningAttempt(context.Background(), f.key, f.handle); !errors.Is(err, credentialledger.ErrInvalidProvisioningAttempt) {
		t.Fatalf("startup recovery left provisioning handle valid: %v", err)
	}
}

func TestActivateRequiresVerifiedModulePayload(t *testing.T) {
	f := newFixture(t)
	f.createPending(t)
	f.verifier.err = errors.New("payload not found")

	if err := f.coordinator.Activate(context.Background(), f.key, f.handle); !errors.Is(err, ErrPayloadUnverified) {
		t.Fatalf("expected ErrPayloadUnverified, got %v", err)
	}
	record, err := f.ledger.Get(context.Background(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != credentialledger.StatePending {
		t.Fatalf("unverified payload changed ownership state: %+v", record)
	}
	f.requireDenied(t)
	if f.verifier.calls != 1 {
		t.Fatalf("verification calls=%d, want 1", f.verifier.calls)
	}
}


func TestNewRequiresPayloadVerifier(t *testing.T) {
	if _, err := New(nil, authorization.NewAuthorizer(), &testDeleter{}, &testVerifier{}); !errors.Is(err, ErrInvalidDependency) {
		t.Fatalf("expected ErrInvalidDependency for missing ledger, got %v", err)
	}
	if _, err := New(&testLedgerStub{}, authorization.NewAuthorizer(), &testDeleter{}, nil); !errors.Is(err, ErrInvalidDependency) {
		t.Fatalf("expected ErrInvalidDependency for missing verifier, got %v", err)
	}
}

type testLedgerStub struct{}

func (*testLedgerStub) CreatePending(context.Context, credentialledger.Key) (credentialledger.Record, error) {
	return credentialledger.Record{}, errors.New("not implemented")
}
func (*testLedgerStub) Get(context.Context, credentialledger.Key) (credentialledger.Record, error) {
	return credentialledger.Record{}, errors.New("not implemented")
}
func (*testLedgerStub) List(context.Context) ([]credentialledger.Record, error) {
	return nil, errors.New("not implemented")
}
func (*testLedgerStub) Transition(context.Context, credentialledger.Key, credentialledger.State, int64, credentialledger.State) (credentialledger.Record, error) {
	return credentialledger.Record{}, errors.New("not implemented")
}
func (*testLedgerStub) CreatePendingWithAttempt(context.Context, credentialledger.Key, [32]byte, time.Time) (credentialledger.Record, error) {
	return credentialledger.Record{}, errors.New("not implemented")
}
func (*testLedgerStub) GetProvisioningAttempt(context.Context, credentialledger.Key, [32]byte, time.Time) (credentialledger.ProvisioningAttempt, error) {
	return credentialledger.ProvisioningAttempt{}, errors.New("not implemented")
}
func (*testLedgerStub) InvalidateProvisioningAttempt(context.Context, credentialledger.Key) error { return nil }
func (*testLedgerStub) ListAbandonedProvisioningRecords(context.Context, time.Time) ([]credentialledger.Key, error) { return nil, nil }

func TestBeginProvisioningCreatesBoundedHandle(t *testing.T) {
	f := newFixture(t)
	session, err := f.coordinator.BeginProvisioning(context.Background(), f.key, time.Minute)
	if err != nil { t.Fatal(err) }
	if session.Handle == "" || !session.ExpiresAt.After(time.Now()) {
		t.Fatalf("invalid provisioning session: %+v", session)
	}
	if err := f.coordinator.validateProvisioningAttempt(context.Background(), f.key, session.Handle); err != nil {
		t.Fatalf("valid handle rejected: %v", err)
	}
	if err := f.coordinator.validateProvisioningAttempt(context.Background(), f.key, session.Handle+"x"); !errors.Is(err, credentialledger.ErrInvalidProvisioningAttempt) && !errors.Is(err, credentialledger.ErrProvisioningAttemptNotFound) {
		t.Fatalf("tampered handle accepted: %v", err)
	}
}

func TestActivationRejectsInvalidProvisioningHandle(t *testing.T) {
	f := newFixture(t)
	f.createPending(t)
	if err := f.coordinator.Activate(context.Background(), f.key, f.handle+"tampered"); !errors.Is(err, credentialledger.ErrInvalidProvisioningAttempt) {
		t.Fatalf("invalid provisioning handle error=%v", err)
	}
	record, err := f.ledger.Get(context.Background(), f.key)
	if err != nil { t.Fatal(err) }
	if record.State != credentialledger.StatePending { t.Fatalf("invalid handle changed state: %+v", record) }
	if f.verifier.calls != 0 { t.Fatalf("payload verifier called %d times for invalid handle", f.verifier.calls) }
}

func TestBeginProvisioningRejectsUnboundedTTL(t *testing.T) {
	f := newFixture(t)
	if _, err := f.coordinator.BeginProvisioning(context.Background(), f.key, MaxProvisioningTTL+time.Second); !errors.Is(err, ErrInvalidProvisioningTTL) {
		t.Fatalf("expected invalid ttl, got %v", err)
	}
}

func TestReconcileExpiresAndCleansPendingProvisioning(t *testing.T) {
	f := newFixture(t)
	session, err := f.coordinator.BeginProvisioning(context.Background(), f.key, time.Millisecond)
	if err != nil { t.Fatal(err) }
	time.Sleep(5 * time.Millisecond)
	if err := f.coordinator.Reconcile(context.Background()); err != nil { t.Fatal(err) }
	record, err := f.ledger.Get(context.Background(), f.key)
	if err != nil { t.Fatal(err) }
	if record.State != credentialledger.StateRevoked {
		t.Fatalf("expired provisioning state=%q, want revoked", record.State)
	}
	if err := f.coordinator.validateProvisioningAttempt(context.Background(), f.key, session.Handle); !errors.Is(err, credentialledger.ErrInvalidProvisioningAttempt) && !errors.Is(err, credentialledger.ErrProvisioningAttemptInvalidated) {
		t.Fatalf("expired handle remained valid: %v", err)
	}
}


func TestProvisioningStatusReturnsDurableOwnershipState(t *testing.T) {
	f := newFixture(t)
	f.createPending(t)
	state, err := f.coordinator.ProvisioningStatus(context.Background(), f.key)
	if err != nil { t.Fatal(err) }
	if state != credentialledger.StatePending { t.Fatalf("status = %q, want pending", state) }
	f.verifier.err = nil
	if err := f.coordinator.Activate(context.Background(), f.key, f.handle); err != nil { t.Fatal(err) }
	state, err = f.coordinator.ProvisioningStatus(context.Background(), f.key)
	if err != nil { t.Fatal(err) }
	if state != credentialledger.StateActive { t.Fatalf("status = %q, want active", state) }
	if err := f.coordinator.Revoke(context.Background(), f.key); err != nil { t.Fatal(err) }
	state, err = f.coordinator.ProvisioningStatus(context.Background(), f.key)
	if err != nil { t.Fatal(err) }
	if state != credentialledger.StateRevoked { t.Fatalf("status = %q, want revoked", state) }
}

func TestProvisioningStatusRejectsUnknownOwnerAndCanceledContext(t *testing.T) {
	f := newFixture(t)
	f.createPending(t)
	other := f.key
	other.WorkloadID = "different-workload"
	if _, err := f.coordinator.ProvisioningStatus(context.Background(), other); !errors.Is(err, credentialledger.ErrNotFound) { t.Fatalf("foreign workload status error = %v, want not found", err) }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.coordinator.ProvisioningStatus(ctx, f.key); !errors.Is(err, context.Canceled) { t.Fatalf("canceled status error = %v, want context canceled", err) }
}
