package composition

import (
	"context"
	"errors"
	"sync"
	"time"

	"pride-plugin-module/domain"
	"pride-plugin-module/host/bootstrapendpoint"
	"pride-plugin-module/host/bootstraptransport"
	"pride-plugin-module/host/runtimeattachment"
	"pride-plugin-module/lifecycle"
	"pride-plugin-module/runtimeprocess"
)

var (
	ErrRuntimeCleanupOwnershipMismatch = errors.New("runtime cleanup process ownership mismatch")
	ErrRuntimeCleanupStateMismatch     = errors.New("runtime attachment is not eligible for cleanup")
)

// RuntimeCleanupSupervisor is the narrow supervisor surface required for
// exact-process cleanup. Implementations must bind all operations to the
// process pointer, immutable runtime identity, and launch operation ID.
type RuntimeCleanupSupervisor interface {
	OwnsProcess(*runtimeprocess.Process, lifecycle.RuntimeIdentity, string) bool
	TerminateOwned(context.Context, *runtimeprocess.Process, lifecycle.RuntimeIdentity, string) error
	Forget(lifecycle.RuntimeIdentity) error
}

// RuntimeBindingStatePublisher refreshes broker-visible authorization state
// after the durable platform binding has changed.
type RuntimeBindingStatePublisher interface {
	PublishAfterBindingChange(context.Context) error
}

// RuntimeCleanupCoordinator turns a disconnected authenticated attachment
// into a durably released attachment. RELEASED requires process reaping,
// endpoint cleanup, fresh recursive containment emptiness evidence, and (when
// configured) revocation of the platform containment binding.
type RuntimeCleanupCoordinator struct {
	mu               sync.Mutex
	repository       runtimeattachment.Repository
	sessions         *BootstrapSessionCoordinator
	supervisor       RuntimeCleanupSupervisor
	endpoints        *bootstrapendpoint.Manager
	containment      runtimeattachment.ContainmentEvidencePort
	bindingRevoker   runtimeattachment.ContainmentBindingRevoker
	bindingPublisher RuntimeBindingStatePublisher
	now              func() time.Time
}

func NewRuntimeCleanupCoordinator(
	repository runtimeattachment.Repository,
	sessions *BootstrapSessionCoordinator,
	supervisor RuntimeCleanupSupervisor,
	endpoints *bootstrapendpoint.Manager,
	containment ...runtimeattachment.ContainmentEvidencePort,
) (*RuntimeCleanupCoordinator, error) {
	if repository == nil || sessions == nil || supervisor == nil || endpoints == nil || len(containment) > 1 {
		return nil, runtimeattachment.ErrInvalidRecord
	}
	var evidence runtimeattachment.ContainmentEvidencePort
	if len(containment) == 1 {
		evidence = containment[0]
	}
	return &RuntimeCleanupCoordinator{
		repository:  repository,
		sessions:    sessions,
		supervisor:  supervisor,
		endpoints:   endpoints,
		containment: evidence,
		now:         time.Now,
	}, nil
}

// SetContainmentBindingRevoker installs the platform binding revoker. It must
// be called during Host composition before cleanup callbacks can run.
func (c *RuntimeCleanupCoordinator) SetContainmentBindingRevoker(revoker runtimeattachment.ContainmentBindingRevoker) error {
	if c == nil || revoker == nil {
		return runtimeattachment.ErrInvalidRecord
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bindingRevoker = revoker
	return nil
}

// SetBindingStatePublisher installs the broker-state publisher. When a
// binding revoker is configured, this publisher should be configured as well
// so broker-visible identities are refreshed after revocation.
func (c *RuntimeCleanupCoordinator) SetBindingStatePublisher(publisher RuntimeBindingStatePublisher) error {
	if c == nil || publisher == nil {
		return runtimeattachment.ErrInvalidRecord
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bindingPublisher = publisher
	return nil
}

// DisconnectAndCleanup processes a disconnect callback for one exact
// connection and process. A stale callback is a no-op. Failures after
// RELEASING leave the durable record there for a later retry.
func (c *RuntimeCleanupCoordinator) DisconnectAndCleanup(
	ctx context.Context,
	identity runtimeattachment.RuntimeIdentity,
	attachmentGeneration int64,
	expected *bootstraptransport.Connection,
	process *runtimeprocess.Process,
) (bool, error) {
	if c == nil || c.repository == nil || c.sessions == nil || c.supervisor == nil ||
		c.endpoints == nil || ctx == nil || identity.Validate() != nil ||
		attachmentGeneration < 1 || process == nil {
		return false, ErrInvalidBootstrapConnection
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	ready, record, err := c.sessions.BeginRelease(ctx, identity, attachmentGeneration, expected)
	if err != nil || !ready {
		return ready, err
	}
	if record.State == runtimeattachment.StateReleased {
		return true, nil
	}
	if err := record.Process.Validate(true); err != nil {
		return false, err
	}

	processIdentity := lifecycle.RuntimeIdentity{
		InstanceID: identity.InstanceID,
		Artifact: lifecycle.RuntimeArtifact{
			PluginID:      domain.PluginID(identity.PluginID),
			PluginVersion: identity.PluginVersion,
			SHA256:        identity.ArtifactSHA256,
		},
	}
	if processIdentity.Validate() != nil || record.LaunchOperationID == "" || record.Process.PID <= 0 {
		return false, runtimeattachment.ErrInvalidRecord
	}
	if !c.supervisor.OwnsProcess(process, processIdentity, record.LaunchOperationID) {
		if _, exited := process.WaitError(); !exited {
			return false, ErrRuntimeCleanupOwnershipMismatch
		}
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	if _, exited := process.WaitError(); !exited {
		if err := c.supervisor.TerminateOwned(ctx, process, processIdentity, record.LaunchOperationID); err != nil {
			return false, err
		}
	}
	// Remove is generation-checked and idempotent. A newer endpoint is never
	// removed by cleanup for an older attachment generation.
	c.endpoints.Remove(identity, attachmentGeneration)

	current, err := c.repository.Get(ctx, identity.InstanceID)
	if err != nil {
		return false, err
	}
	if current.Identity != identity {
		return false, ErrAttachmentIdentityMismatch
	}
	if current.AttachmentGeneration != attachmentGeneration {
		return false, ErrAttachmentGenerationMismatch
	}
	if current.State == runtimeattachment.StateReleased {
		return true, nil
	}
	if current.State != runtimeattachment.StateReleasing {
		return false, ErrRuntimeCleanupStateMismatch
	}
	if c.containment == nil {
		return false, runtimeattachment.ErrContainmentEvidenceRequired
	}
	snapshot, err := c.containment.InspectContainment(ctx, current)
	if err != nil {
		return false, err
	}
	if err := runtimeattachment.RequireEmptyContainment(snapshot); err != nil {
		return false, err
	}
	if c.bindingRevoker != nil {
		if err := c.bindingRevoker.RevokeAfterContainmentEmpty(ctx, current); err != nil {
			return false, err
		}
		if c.bindingPublisher != nil {
			if err := c.bindingPublisher.PublishAfterBindingChange(ctx); err != nil {
				return false, err
			}
		}
	}

	// Keep the supervisor's exact process/operation registration until the
	// containment resolver has taken its fresh snapshot. A resolver may depend
	// on Host-owned supervisor state; forgetting first could destroy the only
	// trusted mapping needed to inspect the runtime boundary.
	if err := c.supervisor.Forget(processIdentity); err != nil {
		return false, err
	}

	next := current
	next.State = runtimeattachment.StateReleased
	next.Revision++
	next.UpdatedAt = c.now().UTC()
	if next.UpdatedAt.Before(current.UpdatedAt) {
		next.UpdatedAt = current.UpdatedAt
	}
	if err := next.Validate(); err != nil {
		return false, err
	}
	if err := c.repository.CompareAndSwap(ctx, next, current.Revision); err != nil {
		return false, err
	}
	return true, nil
}
