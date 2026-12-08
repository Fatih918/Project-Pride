//go:build linux

package linux

import (
	"context"
	"errors"
	"testing"
	"time"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
)

type ownerDeathLockFake struct {
	acquireErr error
	released   int
}

func (f *ownerDeathLockFake) Acquire(context.Context) (func() error, error) {
	if f.acquireErr != nil {
		return nil, f.acquireErr
	}
	return func() error {
		f.released++
		return nil
	}, nil
}

type ownerDeathBindingFake struct {
	bindings       []CgroupBinding
	revoked        int
	removed        int
	markRemovedErr error
}

func (f *ownerDeathBindingFake) ListLatest(context.Context) ([]CgroupBinding, error) {
	return append([]CgroupBinding(nil), f.bindings...), nil
}

func (f *ownerDeathBindingFake) GetLatest(context.Context, string) (CgroupBinding, error) {
	if len(f.bindings) == 0 {
		return CgroupBinding{}, ErrCgroupBindingMissing
	}
	return f.bindings[0], nil
}

func (f *ownerDeathBindingFake) Create(context.Context, CgroupBinding) error {
	return nil
}

func (f *ownerDeathBindingFake) Revoke(context.Context, string, int64, int64) error {
	f.revoked++
	return nil
}

func (f *ownerDeathBindingFake) MarkRemoved(context.Context, string, int64, int64) error {
	if f.markRemovedErr != nil {
		return f.markRemovedErr
	}
	f.removed++
	return nil
}

type ownerDeathUnitFake struct {
	snapshot SystemdUnitSnapshot
	err      error
}

func (f ownerDeathUnitFake) ReadUnit(context.Context, string) (SystemdUnitSnapshot, error) {
	return f.snapshot, f.err
}

type ownerDeathRemoverFake struct {
	calls int
	err   error
}

func (f *ownerDeathRemoverFake) RemoveGeneration(context.Context, CgroupBinding) error {
	f.calls++
	return f.err
}

func ownerDeathTestBinding(state string) CgroupBinding {
	binding := CgroupBinding{
		Identity: lifecycle.RuntimeIdentity{
			InstanceID: "runtime-instance-1",
			Artifact: lifecycle.RuntimeArtifact{
				PluginID:      domain.PluginID("org.example.plugin"),
				PluginVersion: "1.0.0",
				SHA256:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
		},
		OperationID:    "operation-1",
		HostSessionID:  "session-1",
		Generation:     3,
		Revision:       7,
		DeploymentMode: DeploymentSystemdService,
		ManagerUnit:    "pride-host.service",
		State:          state,
		CreatedAt:      time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
		UpdatedAt:      time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
	}
	request := CgroupProvisionRequest{
		Identity:       binding.Identity,
		OperationID:    binding.OperationID,
		HostSessionID:  binding.HostSessionID,
		Generation:     binding.Generation,
		DeploymentMode: binding.DeploymentMode,
		ManagerUnit:    binding.ManagerUnit,
	}
	binding.RelativePath = "system.slice/pride-host.service/" + runtimeCgroupName(request) + "/bootstrap"
	return binding
}

func ownerDeathRecoveryFixture(state, activeState string) (*PayloadBrokerOwnerDeathRecovery, *ownerDeathLockFake, *ownerDeathBindingFake, *ownerDeathRemoverFake) {
	binding := ownerDeathTestBinding(state)
	lock := &ownerDeathLockFake{}
	store := &ownerDeathBindingFake{bindings: []CgroupBinding{binding}}
	remover := &ownerDeathRemoverFake{}
	units := ownerDeathUnitFake{snapshot: SystemdUnitSnapshot{
		Name:                "pride-host.service",
		ControlGroup:        "/system.slice/pride-host.service",
		ActiveState:         activeState,
		Delegate:            true,
		DelegateControllers: []string{"cpu", "memory", "pids", "io"},
	}}
	recovery, _ := NewPayloadBrokerOwnerDeathRecovery(lock, store, store, units, remover, "pride-host.service")
	return recovery, lock, store, remover
}

func TestOwnerDeathRecoveryRevokesBeforeRemovingAndRecordsEvidence(t *testing.T) {
	recovery, lock, store, remover := ownerDeathRecoveryFixture(CgroupBindingReady, "inactive")
	if err := recovery.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if store.revoked != 1 || remover.calls != 1 || store.removed != 1 || lock.released != 1 {
		t.Fatalf("unexpected recovery sequence: revoked=%d backend=%d marked_removed=%d released=%d",
			store.revoked, remover.calls, store.removed, lock.released)
	}
}

func TestOwnerDeathRecoveryRetriesRevokedGenerationWithoutRevokingAgain(t *testing.T) {
	recovery, _, store, remover := ownerDeathRecoveryFixture(CgroupBindingRevoked, "inactive")
	if err := recovery.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if store.revoked != 0 || remover.calls != 1 || store.removed != 1 {
		t.Fatalf("unexpected retry sequence: revoked=%d backend=%d marked_removed=%d", store.revoked, remover.calls, store.removed)
	}
}

func TestOwnerDeathRecoveryRejectsActiveHostBeforeMutation(t *testing.T) {
	recovery, lock, store, remover := ownerDeathRecoveryFixture(CgroupBindingReady, "active")
	if err := recovery.Recover(context.Background()); !errors.Is(err, ErrPayloadBrokerOwnerDeathRecovery) {
		t.Fatalf("expected fail-closed recovery error, got %v", err)
	}
	if store.revoked != 0 || remover.calls != 0 || store.removed != 0 || lock.released != 1 {
		t.Fatalf("active Host must not be modified: revoked=%d backend=%d removed=%d released=%d",
			store.revoked, remover.calls, store.removed, lock.released)
	}
}

func TestOwnerDeathRecoveryKeepsRevokedStateWhenRemovalFails(t *testing.T) {
	recovery, _, store, remover := ownerDeathRecoveryFixture(CgroupBindingReady, "inactive")
	remover.err = errors.New("cgroup still populated")
	if err := recovery.Recover(context.Background()); err == nil {
		t.Fatal("expected removal failure")
	}
	if store.revoked != 1 || remover.calls != 1 || store.removed != 0 {
		t.Fatalf("failed removal must remain revoked and retryable: revoked=%d backend=%d removed=%d",
			store.revoked, remover.calls, store.removed)
	}
}

func TestOwnerDeathRecoveryRejectsBindingOutsideExactUnitCgroup(t *testing.T) {
	recovery, _, store, remover := ownerDeathRecoveryFixture(CgroupBindingReady, "inactive")
	store.bindings[0].RelativePath = "system.slice/other.service/runtime-aaaaaaaaaaaaaaaaaaaaaaaa/bootstrap"
	if err := recovery.Recover(context.Background()); !errors.Is(err, ErrPayloadBrokerOwnerDeathRecovery) {
		t.Fatalf("expected exact-unit path rejection, got %v", err)
	}
	if store.revoked != 0 || remover.calls != 0 || store.removed != 0 {
		t.Fatal("mismatched binding path must not be mutated")
	}
}

func TestOwnerDeathRecoveryRejectsWrongUnitIdentity(t *testing.T) {
	binding := ownerDeathTestBinding(CgroupBindingReady)
	lock := &ownerDeathLockFake{}
	store := &ownerDeathBindingFake{bindings: []CgroupBinding{binding}}
	remover := &ownerDeathRemoverFake{}
	units := ownerDeathUnitFake{snapshot: SystemdUnitSnapshot{
		Name:                "other.service",
		ControlGroup:        "/system.slice/pride-host.service",
		ActiveState:         "inactive",
		Delegate:            true,
		DelegateControllers: []string{"cpu", "memory", "pids", "io"},
	}}
	recovery, err := NewPayloadBrokerOwnerDeathRecovery(lock, store, store, units, remover, "pride-host.service")
	if err != nil {
		t.Fatal(err)
	}
	if err := recovery.Recover(context.Background()); !errors.Is(err, ErrPayloadBrokerOwnerDeathRecovery) {
		t.Fatalf("expected wrong-unit rejection, got %v", err)
	}
	if store.revoked != 0 || remover.calls != 0 {
		t.Fatal("wrong unit must not authorize cleanup")
	}
}

func TestOwnerDeathRecoveryDoesNotClaimRemovedWhenPersistenceFails(t *testing.T) {
	recovery, _, store, remover := ownerDeathRecoveryFixture(CgroupBindingRevoked, "inactive")
	store.markRemovedErr = errors.New("database unavailable")
	if err := recovery.Recover(context.Background()); err == nil {
		t.Fatal("expected persistence failure")
	}
	if remover.calls != 1 || store.removed != 0 {
		t.Fatalf("removed evidence must not be claimed: backend=%d marked=%d", remover.calls, store.removed)
	}
}

func TestOwnerDeathRecoveryAcceptsFailedHostWithNoMainProcess(t *testing.T) {
	recovery, _, store, remover := ownerDeathRecoveryFixture(CgroupBindingReady, "failed")
	if err := recovery.Recover(context.Background()); err != nil {
		t.Fatalf("failed Host with MainPID=0 should be recoverable: %v", err)
	}
	if store.revoked != 1 || remover.calls != 1 || store.removed != 1 {
		t.Fatalf("unexpected failed-Host recovery: revoked=%d remover=%d removed=%d",
			store.revoked, remover.calls, store.removed)
	}
}

func TestOwnerDeathRecoveryAllowsEmptyControlGroupWhenNoGenerationNeedsCleanup(t *testing.T) {
	lock := &ownerDeathLockFake{}
	store := &ownerDeathBindingFake{}
	units := ownerDeathUnitFake{snapshot: SystemdUnitSnapshot{
		Name: "pride-host.service", ActiveState: "inactive", MainPID: 0,
		Delegate: true, DelegateControllers: []string{"cpu", "memory", "pids", "io"},
	}}
	remover := &ownerDeathRemoverFake{}
	recovery, err := NewPayloadBrokerOwnerDeathRecovery(
		lock, store, store, units, remover, "pride-host.service",
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := recovery.Recover(context.Background()); err != nil {
		t.Fatalf("empty Host cgroup with no pending generations should be a no-op: %v", err)
	}
	if lock.released != 1 || store.revoked != 0 || remover.calls != 0 || store.removed != 0 {
		t.Fatalf("unexpected empty recovery: lock=%d revoke=%d remover=%d removed=%d",
			lock.released, store.revoked, remover.calls, store.removed)
	}
}
