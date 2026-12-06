//go:build linux

package composition

import (
	"context"
	"errors"

	"pride-plugin-module/domain"
	linuxcontainment "pride-plugin-module/host/containment/linux"
	"pride-plugin-module/host/runtimeattachment"
	"pride-plugin-module/lifecycle"
)

var ErrLinuxCgroupBindingAttachmentMismatch = errors.New("Linux cgroup binding does not match runtime attachment")

// LinuxCgroupBindingRevoker connects durable runtime cleanup with the
// Host-owned cgroup binding store. RuntimeCleanupCoordinator invokes it only
// after exact process absence and fresh recursive emptiness have been proven.
type LinuxCgroupBindingRevoker struct {
	store linuxcontainment.CgroupBindingStore
}

func NewLinuxCgroupBindingRevoker(store linuxcontainment.CgroupBindingStore) (*LinuxCgroupBindingRevoker, error) {
	if store == nil {
		return nil, runtimeattachment.ErrInvalidRecord
	}
	return &LinuxCgroupBindingRevoker{store: store}, nil
}

// RevokeAfterContainmentEmpty revokes only the latest binding for this exact
// Linux attachment. A matching already-revoked binding is an idempotent retry;
// missing, stale, or mismatched authority fails closed.
func (r *LinuxCgroupBindingRevoker) RevokeAfterContainmentEmpty(
	ctx context.Context,
	record runtimeattachment.Record,
) error {
	if r == nil || r.store == nil || ctx == nil || record.Validate() != nil ||
		record.Platform != "linux" || record.State != runtimeattachment.StateReleasing {
		return runtimeattachment.ErrInvalidRecord
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	binding, err := r.store.GetLatest(ctx, record.Identity.InstanceID)
	if err != nil {
		return err
	}
	expectedIdentity := lifecycle.RuntimeIdentity{
		InstanceID: record.Identity.InstanceID,
		Artifact: lifecycle.RuntimeArtifact{
			PluginID:      domain.PluginID(record.Identity.PluginID),
			PluginVersion: record.Identity.PluginVersion,
			SHA256:        record.Identity.ArtifactSHA256,
		},
	}
	if binding.Validate() != nil || binding.Identity != expectedIdentity ||
		binding.OperationID != record.LaunchOperationID ||
		binding.HostSessionID != record.HostSessionID {
		return ErrLinuxCgroupBindingAttachmentMismatch
	}

	switch binding.State {
	case linuxcontainment.CgroupBindingRevoked:
		return nil
	case linuxcontainment.CgroupBindingReady:
		if err := ctx.Err(); err != nil {
			return err
		}
		return r.store.Revoke(ctx, record.Identity.InstanceID, binding.Generation, binding.Revision)
	default:
		return ErrLinuxCgroupBindingAttachmentMismatch
	}
}

var _ runtimeattachment.ContainmentBindingRevoker = (*LinuxCgroupBindingRevoker)(nil)
