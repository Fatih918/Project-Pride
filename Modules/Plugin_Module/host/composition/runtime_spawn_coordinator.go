package composition

import (
	"context"
	"errors"
	"sync"
	"time"

	"pride-plugin-module/host/runtimeattachment"
)

var (
	ErrAttachmentNotPreparing  = errors.New("runtime attachment is not preparing")
	ErrLaunchOperationMismatch = errors.New("runtime launch operation does not match attachment")
)

// RuntimeSpawnCoordinator persists kernel-verified process identity immediately
// after the Host supervisor starts a worker. It does not launch, authenticate,
// authorize, or terminate the process.
type RuntimeSpawnCoordinator struct {
	mu         sync.Mutex
	repository runtimeattachment.Repository
	identity   runtimeattachment.ProcessIdentityPort
	now        func() time.Time
}

func NewRuntimeSpawnCoordinator(
	repository runtimeattachment.Repository,
	identity runtimeattachment.ProcessIdentityPort,
) (*RuntimeSpawnCoordinator, error) {
	if repository == nil || identity == nil {
		return nil, runtimeattachment.ErrInvalidRecord
	}
	return &RuntimeSpawnCoordinator{
		repository: repository,
		identity:   identity,
		now:        time.Now,
	}, nil
}

// MarkSpawned captures the live process identity and commits PREPARING -> SPAWNED.
// The supplied process handle must originate from the Host-owned supervisor;
// a caller-provided PID alone is not trusted evidence.
func (c *RuntimeSpawnCoordinator) MarkSpawned(
	ctx context.Context,
	identity runtimeattachment.RuntimeIdentity,
	attachmentGeneration int64,
	launchOperationID string,
	process runtimeattachment.ProcessHandle,
	expectedExecutableSHA256 string,
) (runtimeattachment.Record, error) {
	if c == nil || c.repository == nil || c.identity == nil || ctx == nil ||
		identity.Validate() != nil || attachmentGeneration < 1 ||
		launchOperationID == "" || len(launchOperationID) > 128 ||
		process == nil {
		return runtimeattachment.Record{}, runtimeattachment.ErrInvalidRecord
	}
	if err := ctx.Err(); err != nil {
		return runtimeattachment.Record{}, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	record, err := c.repository.Get(ctx, identity.InstanceID)
	if err != nil {
		return runtimeattachment.Record{}, err
	}
	if record.Identity != identity {
		return runtimeattachment.Record{}, ErrAttachmentIdentityMismatch
	}
	if record.AttachmentGeneration != attachmentGeneration {
		return runtimeattachment.Record{}, ErrAttachmentGenerationMismatch
	}
	if record.LaunchOperationID != launchOperationID {
		return runtimeattachment.Record{}, ErrLaunchOperationMismatch
	}
	if record.State != runtimeattachment.StatePreparing || record.Revision < 1 ||
		record.Process != (runtimeattachment.ProcessLocator{}) {
		return runtimeattachment.Record{}, ErrAttachmentNotPreparing
	}
	if err := ctx.Err(); err != nil {
		return runtimeattachment.Record{}, err
	}

	locator, err := c.identity.Capture(ctx, process, expectedExecutableSHA256)
	if err != nil {
		return runtimeattachment.Record{}, err
	}
	if err := locator.Validate(true); err != nil {
		return runtimeattachment.Record{}, err
	}
	if err := ctx.Err(); err != nil {
		return runtimeattachment.Record{}, err
	}

	next := record
	next.State = runtimeattachment.StateSpawned
	next.Process = locator
	next.Revision++
	next.UpdatedAt = c.now().UTC()
	if next.UpdatedAt.Before(record.UpdatedAt) {
		next.UpdatedAt = record.UpdatedAt
	}
	if err := next.Validate(); err != nil {
		return runtimeattachment.Record{}, err
	}
	if err := c.repository.CompareAndSwap(ctx, next, record.Revision); err != nil {
		return runtimeattachment.Record{}, err
	}
	return next, nil
}
