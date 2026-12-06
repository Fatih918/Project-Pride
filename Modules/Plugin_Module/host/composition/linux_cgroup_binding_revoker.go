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
	store   linuxcontainment.CgroupBindingStore
	manager linuxcontainment.CgroupProvisioningManager
}

func NewLinuxCgroupBindingRevoker(
	store linuxcontainment.CgroupBindingStore,
	manager ...linuxcontainment.CgroupProvisioningManager,
) (*LinuxCgroupBindingRevoker, error) {
	if store == nil || len(manager) > 1 || (len(manager) == 1 && manager[0] == nil) {
		return nil, runtimeattachment.ErrInvalidRecord
	}
	revoker := &LinuxCgroupBindingRevoker{store: store}
	if len(manager) == 1 {
		revoker.manager = manager[0]
	}
	return revoker, nil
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
	case linuxcontainment.CgroupBindingReady:
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.store.Revoke(ctx, record.Identity.InstanceID, binding.Generation, binding.Revision); err != nil {
			latest, readErr := r.store.GetLatest(ctx, record.Identity.InstanceID)
			if readErr != nil || latest.Generation != binding.Generation || latest.State != linuxcontainment.CgroupBindingRevoked {
				return err
			}
			binding = latest
		} else {
			binding.State = linuxcontainment.CgroupBindingRevoked
			binding.Revision++
		}
	case linuxcontainment.CgroupBindingRevoked:
		// Continue with idempotent removal when a concrete platform manager is configured.
	default:
		return ErrLinuxCgroupBindingAttachmentMismatch
	}
	if binding.Removed || r.manager == nil {
		return nil
	}
	request := linuxcontainment.CgroupProvisionRequest{
		Identity: binding.Identity, OperationID: binding.OperationID,
		HostSessionID: binding.HostSessionID, Generation: binding.Generation,
		DeploymentMode: binding.DeploymentMode, ManagerUnit: binding.ManagerUnit,
	}
	provisioned := linuxcontainment.ProvisionedCgroup{
		RelativePath: binding.RelativePath, ManagerUnit: binding.ManagerUnit,
	}
	if err := r.manager.Remove(ctx, request, provisioned); err != nil {
		return err
	}
	latest, err := r.store.GetLatest(ctx, record.Identity.InstanceID)
	if err != nil || latest.Generation != binding.Generation ||
		latest.State != linuxcontainment.CgroupBindingRevoked {
		return ErrLinuxCgroupBindingAttachmentMismatch
	}
	if latest.Removed {
		return nil
	}
	return r.store.MarkRemoved(ctx, record.Identity.InstanceID, latest.Generation, latest.Revision)
}

var _ runtimeattachment.ContainmentBindingRevoker = (*LinuxCgroupBindingRevoker)(nil)
