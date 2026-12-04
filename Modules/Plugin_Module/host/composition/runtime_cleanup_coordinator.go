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

// RuntimeCleanupCoordinator turns a disconnected authenticated attachment
// into a durably released attachment. It persists RELEASING before process
// termination and RELEASED only after process reaping and endpoint cleanup.
type RuntimeCleanupCoordinator struct {
	mu         sync.Mutex
	repository runtimeattachment.Repository
	sessions   *BootstrapSessionCoordinator
	supervisor RuntimeCleanupSupervisor
	endpoints  *bootstrapendpoint.Manager
	now        func() time.Time
}

func NewRuntimeCleanupCoordinator(
	repository runtimeattachment.Repository,
	sessions *BootstrapSessionCoordinator,
	supervisor RuntimeCleanupSupervisor,
	endpoints *bootstrapendpoint.Manager,
) (*RuntimeCleanupCoordinator, error) {
	if repository == nil || sessions == nil || supervisor == nil || endpoints == nil {
		return nil, runtimeattachment.ErrInvalidRecord
	}
	return &RuntimeCleanupCoordinator{
		repository: repository,
		sessions:   sessions,
		supervisor: supervisor,
		endpoints:  endpoints,
		now:        time.Now,
	}, nil
}

// DisconnectAndCleanup processes a disconnect callback for one exact
// connection and process. A stale callback is a no-op. Cleanup is retryable:
// failures after RELEASING leave the durable record there for a later retry.
func (c *RuntimeCleanupCoordinator) DisconnectAndCleanup(
	ctx context.Context,
	identity runtimeattachment.RuntimeIdentity,
	attachmentGeneration int64,
	expected *bootstraptransport.Connection,
	process *runtimeprocess.Process,
) (bool, error) {
	if c == nil || c.repository == nil || c.sessions == nil || c.supervisor == nil ||
		c.endpoints == nil || ctx == nil || identity.Validate() != nil ||
		attachmentGeneration < 1 || expected == nil || process == nil {
		return false, ErrInvalidBootstrapConnection
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	record, err := c.repository.Get(ctx, identity.InstanceID)
	if err != nil {
		return false, err
	}
	if record.Identity != identity {
		return false, ErrAttachmentIdentityMismatch
	}
	if record.AttachmentGeneration != attachmentGeneration {
		return false, ErrAttachmentGenerationMismatch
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
	if processIdentity.Validate() != nil {
		return false, runtimeattachment.ErrInvalidRecord
	}

	changed := false
	switch record.State {
	case runtimeattachment.StateAuthenticated:
		changed, err = c.sessions.Disconnect(ctx, identity, attachmentGeneration, expected)
		if err != nil || !changed {
			return changed, err
		}
		record, err = c.repository.Get(ctx, identity.InstanceID)
		if err != nil {
			return false, err
		}
		if record.Identity != identity || record.AttachmentGeneration != attachmentGeneration {
			return false, ErrAttachmentGenerationMismatch
		}
	case runtimeattachment.StateUnknown, runtimeattachment.StateReleasing:
		if _, owned := c.sessions.Get(identity, attachmentGeneration); owned {
			// A live same-generation session supersedes any delayed disconnect.
			return false, nil
		}
	case runtimeattachment.StateReleased:
		return true, nil
	default:
		return false, ErrRuntimeCleanupStateMismatch
	}

	if record.LaunchOperationID == "" ||
		record.Process.PID <= 0 ||
		!c.supervisor.OwnsProcess(process, processIdentity, record.LaunchOperationID) {
		if _, exited := process.WaitError(); !exited {
			return changed, ErrRuntimeCleanupOwnershipMismatch
		}
	}
	if err := ctx.Err(); err != nil {
		return changed, err
	}

	if record.State == runtimeattachment.StateUnknown {
		next := record
		next.State = runtimeattachment.StateReleasing
		next.Revision++
		next.UpdatedAt = c.now().UTC()
		if next.UpdatedAt.Before(record.UpdatedAt) {
			next.UpdatedAt = record.UpdatedAt
		}
		if err := next.Validate(); err != nil {
			return changed, err
		}
		if err := c.repository.CompareAndSwap(ctx, next, record.Revision); err != nil {
			return changed, err
		}
		record = next
	}

	if _, exited := process.WaitError(); !exited {
		if err := c.supervisor.TerminateOwned(ctx, process, processIdentity, record.LaunchOperationID); err != nil {
			return changed, err
		}
	}
	if err := c.supervisor.Forget(processIdentity); err != nil {
		return changed, err
	}

	// Remove is generation-checked and idempotent. A newer endpoint is never
	// removed by cleanup for an older attachment generation.
	c.endpoints.Remove(identity, attachmentGeneration)

	current, err := c.repository.Get(ctx, identity.InstanceID)
	if err != nil {
		return changed, err
	}
	if current.Identity != identity {
		return changed, ErrAttachmentIdentityMismatch
	}
	if current.AttachmentGeneration != attachmentGeneration {
		return changed, ErrAttachmentGenerationMismatch
	}
	if current.State == runtimeattachment.StateReleased {
		return true, nil
	}
	if current.State != runtimeattachment.StateReleasing {
		return changed, ErrRuntimeCleanupStateMismatch
	}

	next := current
	next.State = runtimeattachment.StateReleased
	next.Revision++
	next.UpdatedAt = c.now().UTC()
	if next.UpdatedAt.Before(current.UpdatedAt) {
		next.UpdatedAt = current.UpdatedAt
	}
	if err := next.Validate(); err != nil {
		return changed, err
	}
	if err := c.repository.CompareAndSwap(ctx, next, current.Revision); err != nil {
		return changed, err
	}
	return true, nil
}
