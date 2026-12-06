//go:build linux

package composition

import (
	"context"
	"errors"
	"testing"
	"time"

	"pride-plugin-module/domain"
	linuxcontainment "pride-plugin-module/host/containment/linux"
	"pride-plugin-module/host/runtimeattachment"
	"pride-plugin-module/lifecycle"
)

type fakeLinuxCgroupBindingStore struct {
	binding        linuxcontainment.CgroupBinding
	getErr         error
	revokeErr      error
	revokes        int
	markRemovedErr error
	marksRemoved   int
}

func (s *fakeLinuxCgroupBindingStore) Create(context.Context, linuxcontainment.CgroupBinding) error {
	return errors.New("not implemented")
}

func (s *fakeLinuxCgroupBindingStore) GetLatest(context.Context, string) (linuxcontainment.CgroupBinding, error) {
	if s.getErr != nil {
		return linuxcontainment.CgroupBinding{}, s.getErr
	}
	return s.binding, nil
}

func (s *fakeLinuxCgroupBindingStore) Revoke(_ context.Context, instanceID string, generation, revision int64) error {
	s.revokes++
	if s.revokeErr != nil {
		return s.revokeErr
	}
	if instanceID != s.binding.Identity.InstanceID || generation != s.binding.Generation || revision != s.binding.Revision {
		return linuxcontainment.ErrCgroupBindingConflict
	}
	s.binding.State = linuxcontainment.CgroupBindingRevoked
	s.binding.Revision++
	return nil
}
func (s *fakeLinuxCgroupBindingStore) MarkRemoved(_ context.Context, instanceID string, generation, revision int64) error {
	s.marksRemoved++
	if s.markRemovedErr != nil {
		return s.markRemovedErr
	}
	if instanceID != s.binding.Identity.InstanceID || generation != s.binding.Generation ||
		revision != s.binding.Revision || s.binding.State != linuxcontainment.CgroupBindingRevoked {
		return linuxcontainment.ErrCgroupBindingConflict
	}
	s.binding.Removed = true
	s.binding.Revision++
	return nil
}

func readyLinuxBinding(record runtimeattachment.Record) linuxcontainment.CgroupBinding {
	return linuxcontainment.CgroupBinding{
		Identity: lifecycle.RuntimeIdentity{
			InstanceID: record.Identity.InstanceID,
			Artifact: lifecycle.RuntimeArtifact{
				PluginID:      domain.PluginID(record.Identity.PluginID),
				PluginVersion: record.Identity.PluginVersion,
				SHA256:        record.Identity.ArtifactSHA256,
			},
		},
		OperationID:    record.LaunchOperationID,
		HostSessionID:  record.HostSessionID,
		Generation:     1,
		Revision:       1,
		DeploymentMode: linuxcontainment.DeploymentDesktop,
		RelativePath:   "user.slice/pride/runtime-1/payload",
		State:          linuxcontainment.CgroupBindingReady,
		CreatedAt:      time.Now().UTC(),
		UpdatedAt:      time.Now().UTC(),
	}
}

func TestLinuxCgroupBindingRevokerRevokesExactReadyBinding(t *testing.T) {
	record := cleanupRecord()
	record.State = runtimeattachment.StateReleasing
	store := &fakeLinuxCgroupBindingStore{binding: readyLinuxBinding(record)}
	manager := &fakeLinuxCgroupProvisioningManager{}
	revoker, err := NewLinuxCgroupBindingRevoker(store, manager)
	if err != nil {
		t.Fatal(err)
	}

	if err := revoker.RevokeAfterContainmentEmpty(context.Background(), record); err != nil {
		t.Fatalf("RevokeAfterContainmentEmpty() error = %v", err)
	}
	if store.revokes != 1 || store.binding.State != linuxcontainment.CgroupBindingRevoked ||
		!store.binding.Removed || store.binding.Revision != 3 || manager.removes != 1 {
		t.Fatalf("binding after cleanup = %+v, revokes=%d removals=%d",
			store.binding, store.revokes, manager.removes)
	}
}

func TestLinuxCgroupBindingRevokerTreatsMatchingRevocationAsIdempotent(t *testing.T) {
	record := cleanupRecord()
	record.State = runtimeattachment.StateReleasing
	binding := readyLinuxBinding(record)
	binding.State = linuxcontainment.CgroupBindingRevoked
	binding.Revision = 2
	store := &fakeLinuxCgroupBindingStore{binding: binding}
	manager := &fakeLinuxCgroupProvisioningManager{}
	revoker, err := NewLinuxCgroupBindingRevoker(store, manager)
	if err != nil {
		t.Fatal(err)
	}

	if err := revoker.RevokeAfterContainmentEmpty(context.Background(), record); err != nil {
		t.Fatalf("idempotent revocation error = %v", err)
	}
	if store.revokes != 0 || !store.binding.Removed || manager.removes != 1 {
		t.Fatalf("already-revoked cleanup: revokes=%d removed=%v manager removals=%d",
			store.revokes, store.binding.Removed, manager.removes)
	}
}

func TestLinuxCgroupBindingRevokerRejectsHostSessionMismatch(t *testing.T) {
	record := cleanupRecord()
	record.State = runtimeattachment.StateReleasing
	binding := readyLinuxBinding(record)
	binding.HostSessionID = "previous-host-session"
	store := &fakeLinuxCgroupBindingStore{binding: binding}
	manager := &fakeLinuxCgroupProvisioningManager{}
	revoker, err := NewLinuxCgroupBindingRevoker(store, manager)
	if err != nil {
		t.Fatal(err)
	}

	if err := revoker.RevokeAfterContainmentEmpty(context.Background(), record); !errors.Is(err, ErrLinuxCgroupBindingAttachmentMismatch) {
		t.Fatalf("revocation error = %v, want attachment mismatch", err)
	}
	if store.revokes != 0 {
		t.Fatalf("Revoke calls = %d, want 0 on Host session mismatch", store.revokes)
	}
}

func TestLinuxCgroupBindingRevokerFailsClosedOnMissingBinding(t *testing.T) {
	record := cleanupRecord()
	record.State = runtimeattachment.StateReleasing
	store := &fakeLinuxCgroupBindingStore{getErr: linuxcontainment.ErrCgroupBindingMissing}
	manager := &fakeLinuxCgroupProvisioningManager{}
	revoker, err := NewLinuxCgroupBindingRevoker(store, manager)
	if err != nil {
		t.Fatal(err)
	}

	if err := revoker.RevokeAfterContainmentEmpty(context.Background(), record); !errors.Is(err, linuxcontainment.ErrCgroupBindingMissing) {
		t.Fatalf("revocation error = %v, want missing binding", err)
	}
	if store.revokes != 0 {
		t.Fatalf("Revoke calls = %d, want 0 for missing binding", store.revokes)
	}
}

type fakeLinuxCgroupProvisioningManager struct {
	removes int
	err     error
	request linuxcontainment.CgroupProvisionRequest
	binding linuxcontainment.ProvisionedCgroup
}

func (m *fakeLinuxCgroupProvisioningManager) Provision(context.Context, linuxcontainment.CgroupProvisionRequest) (linuxcontainment.ProvisionedCgroup, error) {
	return linuxcontainment.ProvisionedCgroup{}, errors.New("not used")
}
func (m *fakeLinuxCgroupProvisioningManager) Verify(context.Context, linuxcontainment.CgroupProvisionRequest, linuxcontainment.ProvisionedCgroup) error {
	return errors.New("not used")
}
func (m *fakeLinuxCgroupProvisioningManager) Remove(_ context.Context, request linuxcontainment.CgroupProvisionRequest, binding linuxcontainment.ProvisionedCgroup) error {
	m.removes++
	m.request, m.binding = request, binding
	return m.err
}

func TestLinuxCgroupBindingRevokerRemovesCgroupBeforeMarkingGenerationReusable(t *testing.T) {
	record := cleanupRecord()
	record.State = runtimeattachment.StateReleasing
	binding := readyLinuxBinding(record)
	binding.DeploymentMode = linuxcontainment.DeploymentSystemdService
	binding.ManagerUnit = "pride-host.service"
	binding.RelativePath = "system.slice/pride-host.service/runtime-one/bootstrap"
	store := &fakeLinuxCgroupBindingStore{binding: binding}
	manager := &fakeLinuxCgroupProvisioningManager{}
	revoker, err := NewLinuxCgroupBindingRevoker(store, manager)
	if err != nil {
		t.Fatal(err)
	}
	if err := revoker.RevokeAfterContainmentEmpty(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	if store.binding.State != linuxcontainment.CgroupBindingRevoked || !store.binding.Removed ||
		store.binding.Revision != 3 || manager.removes != 1 || store.marksRemoved != 1 {
		t.Fatalf("cleanup state=%+v removes=%d marks=%d", store.binding, manager.removes, store.marksRemoved)
	}
	if manager.request.OperationID != record.LaunchOperationID ||
		manager.request.HostSessionID != record.HostSessionID ||
		manager.binding.RelativePath != binding.RelativePath {
		t.Fatalf("manager removal was not bound to exact attachment: request=%+v binding=%+v", manager.request, manager.binding)
	}
}

func TestLinuxCgroupBindingRevokerKeepsGenerationBlockedWhenRemovalFails(t *testing.T) {
	record := cleanupRecord()
	record.State = runtimeattachment.StateReleasing
	binding := readyLinuxBinding(record)
	binding.DeploymentMode = linuxcontainment.DeploymentSystemdService
	binding.ManagerUnit = "pride-host.service"
	binding.RelativePath = "system.slice/pride-host.service/runtime-one/bootstrap"
	store := &fakeLinuxCgroupBindingStore{binding: binding}
	manager := &fakeLinuxCgroupProvisioningManager{err: errors.New("subtree still populated")}
	revoker, _ := NewLinuxCgroupBindingRevoker(store, manager)
	if err := revoker.RevokeAfterContainmentEmpty(context.Background(), record); err == nil {
		t.Fatal("expected cgroup removal failure")
	}
	if store.binding.State != linuxcontainment.CgroupBindingRevoked || store.binding.Removed {
		t.Fatalf("binding = %+v, want revoked and not removed", store.binding)
	}
	manager.err = nil
	if err := revoker.RevokeAfterContainmentEmpty(context.Background(), record); err != nil {
		t.Fatalf("removal retry failed: %v", err)
	}
	if !store.binding.Removed || manager.removes != 2 {
		t.Fatalf("retry state=%+v removes=%d", store.binding, manager.removes)
	}
}
