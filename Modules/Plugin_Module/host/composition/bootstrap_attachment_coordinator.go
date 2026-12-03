package composition

import (
	"context"
	"errors"
	"sync"
	"time"

	"pride-plugin-module/host/bootstrapendpoint"
	"pride-plugin-module/host/runtimeattachment"
)

var (
	ErrAttachmentPreparation     = errors.New("runtime attachment preparation failed")
	ErrAttachmentAlreadyPrepared = errors.New("runtime attachment is already prepared")
)

// BootstrapAttachmentCoordinator commits endpoint ownership and its durable
// PREPARING record as one host-controlled preparation operation. It does not
// launch a process or authorize a Plugin payload.
type BootstrapAttachmentCoordinator struct {
	mu         sync.Mutex
	repository runtimeattachment.Repository
	endpoints  *bootstrapendpoint.Manager
	now        func() time.Time
}

func NewBootstrapAttachmentCoordinator(
	repository runtimeattachment.Repository,
	endpoints *bootstrapendpoint.Manager,
) (*BootstrapAttachmentCoordinator, error) {
	if repository == nil || endpoints == nil {
		return nil, runtimeattachment.ErrInvalidRecord
	}
	return &BootstrapAttachmentCoordinator{
		repository: repository,
		endpoints:  endpoints,
		now:        time.Now,
	}, nil
}

// Prepare creates the private endpoint, fills its opaque locators into the
// attachment record, and persists PREPARING before returning. If persistence
// fails, the newly created endpoint is removed and closed.
func (c *BootstrapAttachmentCoordinator) Prepare(
	ctx context.Context,
	record runtimeattachment.Record,
) (runtimeattachment.Record, error) {
	if c == nil || c.repository == nil || c.endpoints == nil || ctx == nil ||
		record.Identity.Validate() != nil || record.AttachmentGeneration < 1 ||
		record.State != runtimeattachment.StatePreparing || record.Revision != 1 ||
		record.Process != (runtimeattachment.ProcessLocator{}) ||
		record.HostSessionID == "" || len(record.HostSessionID) > 128 ||
		record.LaunchOperationID == "" || len(record.LaunchOperationID) > 128 {
		return runtimeattachment.Record{}, runtimeattachment.ErrInvalidRecord
	}
	if err := ctx.Err(); err != nil {
		return runtimeattachment.Record{}, err
	}

	platform := bootstrapendpoint.Platform(record.Platform)
	switch platform {
	case bootstrapendpoint.PlatformLinux, bootstrapendpoint.PlatformDarwin, bootstrapendpoint.PlatformWindows:
	default:
		return runtimeattachment.Record{}, runtimeattachment.ErrInvalidRecord
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return runtimeattachment.Record{}, err
	}
	if _, err := c.repository.Get(ctx, record.Identity.InstanceID); err == nil {
		return runtimeattachment.Record{}, ErrAttachmentAlreadyPrepared
	} else if !errors.Is(err, runtimeattachment.ErrNotFound) {
		return runtimeattachment.Record{}, err
	}

	descriptor, err := c.endpoints.Create(ctx, bootstrapendpoint.Request{
		Identity:             record.Identity,
		AttachmentGeneration: record.AttachmentGeneration,
		Platform:             platform,
	})
	if err != nil {
		return runtimeattachment.Record{}, err
	}

	record.WorkspaceLocator = descriptor.WorkspaceLocator
	record.EndpointLocator = descriptor.EndpointLocator
	if record.CreatedAt.IsZero() {
		record.CreatedAt = c.now().UTC()
	}
	if record.UpdatedAt.IsZero() {
		record.UpdatedAt = record.CreatedAt
	}
	if err := record.Validate(); err != nil {
		c.endpoints.Remove(record.Identity, record.AttachmentGeneration)
		return runtimeattachment.Record{}, err
	}
	if err := ctx.Err(); err != nil {
		c.endpoints.Remove(record.Identity, record.AttachmentGeneration)
		return runtimeattachment.Record{}, err
	}
	if err := c.repository.Create(ctx, record); err != nil {
		c.endpoints.Remove(record.Identity, record.AttachmentGeneration)
		return runtimeattachment.Record{}, err
	}
	return record, nil
}
