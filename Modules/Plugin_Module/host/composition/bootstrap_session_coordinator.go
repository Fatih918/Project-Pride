package composition

import (
	"context"
	"errors"
	"sync"
	"time"

	"pride-plugin-module/host/bootstraptransport"
	"pride-plugin-module/host/runtimeattachment"
)

var (
	ErrAttachmentNotAuthenticated   = errors.New("runtime attachment is not authenticated")
	ErrAttachmentIdentityMismatch   = errors.New("runtime attachment identity mismatch")
	ErrAttachmentGenerationMismatch = errors.New("runtime attachment generation mismatch")
)

// BootstrapSessionCoordinator serializes durable attachment transitions with
// ownership of the corresponding authenticated Bootstrap connection.
// The owner is intentionally private so all session mutations pass this
// coordinator's ordering boundary.
type BootstrapSessionCoordinator struct {
	mu         sync.Mutex
	repository runtimeattachment.Repository
	owner      *BootstrapConnectionOwner
	now        func() time.Time
}

func NewBootstrapSessionCoordinator(repository runtimeattachment.Repository) (*BootstrapSessionCoordinator, error) {
	if repository == nil {
		return nil, runtimeattachment.ErrInvalidRecord
	}
	return &BootstrapSessionCoordinator{
		repository: repository,
		owner:      NewBootstrapConnectionOwner(),
		now:        time.Now,
	}, nil
}

// Adopt accepts only the private handoff produced after OS peer
// authentication, a fresh Bootstrap v2 handshake, and the durable
// SPAWNED -> AUTHENTICATED transition have all succeeded.
func (c *BootstrapSessionCoordinator) Adopt(
	ctx context.Context,
	authenticated *AuthenticatedBootstrapConnection,
) error {
	if authenticated == nil {
		return ErrInvalidBootstrapConnection
	}
	identity := authenticated.identity
	attachmentGeneration := authenticated.attachmentGeneration
	connection := authenticated.connection
	if c == nil || c.repository == nil || c.owner == nil ||
		identity.Validate() != nil || attachmentGeneration < 1 ||
		connection == nil || connection.SessionConn == nil || connection.Dispatcher == nil {
		_ = authenticated.Close()
		return ErrInvalidBootstrapConnection
	}
	if err := ctx.Err(); err != nil {
		_ = authenticated.Close()
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	record, err := c.repository.Get(ctx, identity.InstanceID)
	if err != nil {
		_ = connection.Close()
		return err
	}
	if record.Identity != identity {
		_ = connection.Close()
		return ErrAttachmentIdentityMismatch
	}
	if record.AttachmentGeneration != attachmentGeneration {
		_ = connection.Close()
		return ErrAttachmentGenerationMismatch
	}
	if record.State != runtimeattachment.StateAuthenticated {
		_ = connection.Close()
		return ErrAttachmentNotAuthenticated
	}
	if err := ctx.Err(); err != nil {
		_ = connection.Close()
		return err
	}
	return c.owner.Adopt(identity, attachmentGeneration, connection)
}

// Disconnect records UNKNOWN before relinquishing the exact current session.
// A stale callback for a replaced connection is a no-op and cannot mutate the
// durable record. A persistence failure leaves ownership unchanged so the
// caller can retry/reconcile rather than silently losing evidence.
func (c *BootstrapSessionCoordinator) Disconnect(
	ctx context.Context,
	identity runtimeattachment.RuntimeIdentity,
	attachmentGeneration int64,
	expected *bootstraptransport.Connection,
) (bool, error) {
	if c == nil || c.repository == nil || c.owner == nil ||
		identity.Validate() != nil || attachmentGeneration < 1 || expected == nil {
		return false, ErrInvalidBootstrapConnection
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	current, ok := c.owner.Get(identity, attachmentGeneration)
	if !ok || current != expected {
		return false, nil
	}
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
	if record.State != runtimeattachment.StateAuthenticated {
		return false, ErrAttachmentNotAuthenticated
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	next := record
	next.State = runtimeattachment.StateUnknown
	next.Revision++
	next.UpdatedAt = c.now().UTC()
	if next.UpdatedAt.Before(record.UpdatedAt) {
		next.UpdatedAt = record.UpdatedAt
	}
	if err := c.repository.CompareAndSwap(ctx, next, record.Revision); err != nil {
		return false, err
	}
	if !c.owner.RemoveConnection(identity, attachmentGeneration, expected) {
		// This should be unreachable because the owner is private and all
		// mutations are serialized by c.mu. Fail closed if that invariant breaks.
		return false, ErrInvalidBootstrapConnection
	}
	return true, nil
}

// Get returns the currently owned connection for an exact attachment
// generation. The returned connection is borrowed and must not be closed by
// the caller.
func (c *BootstrapSessionCoordinator) Get(
	identity runtimeattachment.RuntimeIdentity,
	attachmentGeneration int64,
) (*bootstraptransport.Connection, bool) {
	if c == nil || c.owner == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.owner.Get(identity, attachmentGeneration)
}

// CloseAll permanently closes all owned sessions. It is intended for Host
// shutdown after new connection adoption has been stopped.
func (c *BootstrapSessionCoordinator) CloseAll() {
	if c == nil || c.owner == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.owner.CloseAll()
}
