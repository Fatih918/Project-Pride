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
	binding   linuxcontainment.CgroupBinding
	getErr    error
	revokeErr error
	revokes   int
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
	revoker, err := NewLinuxCgroupBindingRevoker(store)
	if err != nil {
		t.Fatal(err)
	}

	if err := revoker.RevokeAfterContainmentEmpty(context.Background(), record); err != nil {
		t.Fatalf("RevokeAfterContainmentEmpty() error = %v", err)
	}
	if store.revokes != 1 || store.binding.State != linuxcontainment.CgroupBindingRevoked ||
		store.binding.Revision != 2 {
		t.Fatalf("binding after revoke = state %s revision %d, revokes %d",
			store.binding.State, store.binding.Revision, store.revokes)
	}
}

func TestLinuxCgroupBindingRevokerTreatsMatchingRevocationAsIdempotent(t *testing.T) {
	record := cleanupRecord()
	record.State = runtimeattachment.StateReleasing
	binding := readyLinuxBinding(record)
	binding.State = linuxcontainment.CgroupBindingRevoked
	binding.Revision = 2
	store := &fakeLinuxCgroupBindingStore{binding: binding}
	revoker, err := NewLinuxCgroupBindingRevoker(store)
	if err != nil {
		t.Fatal(err)
	}

	if err := revoker.RevokeAfterContainmentEmpty(context.Background(), record); err != nil {
		t.Fatalf("idempotent revocation error = %v", err)
	}
	if store.revokes != 0 {
		t.Fatalf("Revoke calls = %d, want 0 for already-revoked binding", store.revokes)
	}
}

func TestLinuxCgroupBindingRevokerRejectsHostSessionMismatch(t *testing.T) {
	record := cleanupRecord()
	record.State = runtimeattachment.StateReleasing
	binding := readyLinuxBinding(record)
	binding.HostSessionID = "previous-host-session"
	store := &fakeLinuxCgroupBindingStore{binding: binding}
	revoker, err := NewLinuxCgroupBindingRevoker(store)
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
	revoker, err := NewLinuxCgroupBindingRevoker(store)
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
