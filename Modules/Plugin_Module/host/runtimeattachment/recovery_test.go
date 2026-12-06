package runtimeattachment

import (
	"context"
	"errors"
	"testing"
	"time"
)

type recoveryIdentityPort struct {
	presence ProcessPresence
	err      error
	calls    int
	locator  ProcessLocator
}

func (p *recoveryIdentityPort) Capture(context.Context, ProcessHandle, string) (ProcessLocator, error) {
	return ProcessLocator{}, ErrInvalidRecord
}

func (p *recoveryIdentityPort) Verify(_ context.Context, locator ProcessLocator) (ProcessPresence, error) {
	p.calls++
	p.locator = locator
	return p.presence, p.err
}

type recoveryBindingRevoker struct {
	calls int
	err   error
}

func (r *recoveryBindingRevoker) RevokeAfterContainmentEmpty(context.Context, Record) error {
	r.calls++
	return r.err
}

type recoveryContainmentPort struct {
	snapshot ContainmentSnapshot
	err      error
	calls    int
}

func (p *recoveryContainmentPort) InspectContainment(_ context.Context, _ Record) (ContainmentSnapshot, error) {
	p.calls++
	return p.snapshot, p.err
}

func emptyContainmentSnapshot() ContainmentSnapshot {
	return ContainmentSnapshot{
		RuntimeBoundary: ContainmentEmpty,
		PayloadBoundary: ContainmentEmpty,
		ObservedAt:      time.Now().UTC(),
	}
}

func releasingTestRecord(t *testing.T, repo *SQLiteRepository) Record {
	t.Helper()
	ctx := context.Background()
	preparing := testRecord(StatePreparing, 1)
	if err := repo.Create(ctx, preparing); err != nil {
		t.Fatal(err)
	}
	spawned := preparing
	spawned.State = StateSpawned
	spawned.Revision++
	spawned.Process = ProcessLocator{
		PID: 4321, ProcessGeneration: "boot:process-start",
		OSIdentity: "1000", ExecutableIdentity: "device:inode:digest",
	}
	spawned.UpdatedAt = preparing.UpdatedAt.Add(time.Second)
	if err := repo.CompareAndSwap(ctx, spawned, preparing.Revision); err != nil {
		t.Fatal(err)
	}
	releasing := spawned
	releasing.State = StateReleasing
	releasing.Revision++
	releasing.UpdatedAt = spawned.UpdatedAt.Add(time.Second)
	if err := repo.CompareAndSwap(ctx, releasing, spawned.Revision); err != nil {
		t.Fatal(err)
	}
	return releasing
}

func TestAttachmentRecoveryReleasesOnlyVerifiedAbsentProcess(t *testing.T) {
	repo, db := testRepository(t)
	defer db.Close()
	record := releasingTestRecord(t, repo)
	port := &recoveryIdentityPort{presence: ProcessAbsent}
	containment := &recoveryContainmentPort{snapshot: emptyContainmentSnapshot()}
	recovery, err := NewAttachmentRecovery(repo, port, containment)
	if err != nil {
		t.Fatal(err)
	}
	recovery.now = func() time.Time { return record.UpdatedAt.Add(3 * time.Second) }
	if err := recovery.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(context.Background(), record.Identity.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateReleased || got.Revision != record.Revision+1 {
		t.Fatalf("recovered record = state %s revision %d", got.State, got.Revision)
	}
	if containment.calls != 1 {
		t.Fatalf("containment evidence calls = %d, want 1", containment.calls)
	}
	if port.calls != 1 || port.locator != record.Process {
		t.Fatalf("identity verification did not use exact persisted locator: calls=%d locator=%#v", port.calls, port.locator)
	}
}

func TestAttachmentRecoveryLeavesPresentProcessReleasing(t *testing.T) {
	repo, db := testRepository(t)
	defer db.Close()
	record := releasingTestRecord(t, repo)
	port := &recoveryIdentityPort{presence: ProcessPresent}
	recovery, _ := NewAttachmentRecovery(repo, port)
	if err := recovery.Reconcile(context.Background()); !errors.Is(err, ErrAttachmentRecoveryRequired) {
		t.Fatalf("Reconcile() error = %v, want recovery required", err)
	}
	got, err := repo.Get(context.Background(), record.Identity.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateReleasing || got.Revision != record.Revision {
		t.Fatalf("present process was mutated: %#v", got)
	}
}

func TestAttachmentRecoveryLeavesAmbiguousProcessReleasing(t *testing.T) {
	repo, db := testRepository(t)
	defer db.Close()
	record := releasingTestRecord(t, repo)
	port := &recoveryIdentityPort{presence: ProcessUnknown}
	recovery, _ := NewAttachmentRecovery(repo, port)
	if err := recovery.Reconcile(context.Background()); !errors.Is(err, ErrAttachmentRecoveryRequired) {
		t.Fatalf("Reconcile() error = %v, want recovery required", err)
	}
	got, err := repo.Get(context.Background(), record.Identity.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateReleasing {
		t.Fatalf("ambiguous process state changed to %s", got.State)
	}
}

func TestAttachmentRecoveryIgnoresOtherActiveStates(t *testing.T) {
	repo, db := testRepository(t)
	defer db.Close()
	record := testRecord(StatePreparing, 1)
	if err := repo.Create(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	port := &recoveryIdentityPort{presence: ProcessAbsent}
	recovery, _ := NewAttachmentRecovery(repo, port)
	if err := recovery.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile() error = %v, want nil for states owned by other recovery passes", err)
	}
	if port.calls != 0 {
		t.Fatalf("process identity port called for non-releasing state %d times", port.calls)
	}
	got, err := repo.Get(context.Background(), record.Identity.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StatePreparing || got.Revision != record.Revision {
		t.Fatalf("non-releasing attachment was mutated: %#v", got)
	}
}

func TestAttachmentRecoveryKeepsReleasingWhenDescendantRemains(t *testing.T) {
	repo, db := testRepository(t)
	defer db.Close()
	record := releasingTestRecord(t, repo)
	identity := &recoveryIdentityPort{presence: ProcessAbsent}
	snapshot := emptyContainmentSnapshot()
	snapshot.RuntimeBoundary = ContainmentPopulated
	containment := &recoveryContainmentPort{snapshot: snapshot}
	recovery, err := NewAttachmentRecovery(repo, identity, containment)
	if err != nil {
		t.Fatal(err)
	}
	if err := recovery.Reconcile(context.Background()); !errors.Is(err, ErrAttachmentRecoveryRequired) {
		t.Fatalf("Reconcile() error = %v, want recovery required", err)
	}
	got, err := repo.Get(context.Background(), record.Identity.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateReleasing || got.Revision != record.Revision {
		t.Fatalf("populated runtime subtree was finalized: %#v", got)
	}
}

func TestAttachmentRecoveryRequiresContainmentAdapter(t *testing.T) {
	repo, db := testRepository(t)
	defer db.Close()
	record := releasingTestRecord(t, repo)
	recovery, err := NewAttachmentRecovery(repo, &recoveryIdentityPort{presence: ProcessAbsent})
	if err != nil {
		t.Fatal(err)
	}
	if err := recovery.Reconcile(context.Background()); !errors.Is(err, ErrAttachmentRecoveryRequired) {
		t.Fatalf("Reconcile() error = %v, want recovery required", err)
	}
	got, err := repo.Get(context.Background(), record.Identity.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateReleasing {
		t.Fatalf("record state = %s, want RELEASING", got.State)
	}
}


func TestAttachmentRecoveryRevokesBindingBeforeFinalizingRelease(t *testing.T) {
	repo, db := testRepository(t)
	defer db.Close()
	record := releasingTestRecord(t, repo)
	identity := &recoveryIdentityPort{presence: ProcessAbsent}
	containment := &recoveryContainmentPort{snapshot: emptyContainmentSnapshot()}
	recovery, err := NewAttachmentRecovery(repo, identity, containment)
	if err != nil {
		t.Fatal(err)
	}
	revoker := &recoveryBindingRevoker{}
	if err := recovery.SetContainmentBindingRevoker(revoker); err != nil {
		t.Fatal(err)
	}

	if err := recovery.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	got, err := repo.Get(context.Background(), record.Identity.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if revoker.calls != 1 || got.State != StateReleased {
		t.Fatalf("revocations = %d, state = %s; want one revocation before RELEASED", revoker.calls, got.State)
	}
}

func TestAttachmentRecoveryRetainsReleasingWhenBindingRevocationFails(t *testing.T) {
	repo, db := testRepository(t)
	defer db.Close()
	record := releasingTestRecord(t, repo)
	identity := &recoveryIdentityPort{presence: ProcessAbsent}
	containment := &recoveryContainmentPort{snapshot: emptyContainmentSnapshot()}
	recovery, err := NewAttachmentRecovery(repo, identity, containment)
	if err != nil {
		t.Fatal(err)
	}
	revoker := &recoveryBindingRevoker{err: errors.New("binding store unavailable")}
	if err := recovery.SetContainmentBindingRevoker(revoker); err != nil {
		t.Fatal(err)
	}

	if err := recovery.Reconcile(context.Background()); err == nil {
		t.Fatal("Reconcile() error = nil, want binding revocation failure")
	}
	got, err := repo.Get(context.Background(), record.Identity.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if revoker.calls != 1 || got.State != StateReleasing || got.Revision != record.Revision {
		t.Fatalf("revocations = %d, state = %s revision = %d; want one attempt and unchanged RELEASING record",
			revoker.calls, got.State, got.Revision)
	}
}
