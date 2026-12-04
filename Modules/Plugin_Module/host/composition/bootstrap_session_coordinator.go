package composition

import (
	"context"
	"errors"
	"sync"
	"time"

	"pride-plugin-module/host/bootstraptransport"
	"pride-plugin-module/host/runtimeattachment"
)

const failedAdoptionReconciliationTimeout = 2 * time.Second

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
//
// If adoption is abandoned after consuming the handoff, the transport is
// closed and the exact still-authenticated durable attachment is reconciled
// to UNKNOWN. Reconciliation uses a bounded context independent of caller
// cancellation so cancellation cannot strand a dead session as AUTHENTICATED.
func (c *BootstrapSessionCoordinator) Adopt(
	ctx context.Context,
	authenticated *AuthenticatedBootstrapConnection,
) error {
	identity, attachmentGeneration, connection := authenticated.take()
	if c == nil || c.repository == nil || c.owner == nil ||
		identity.Validate() != nil || attachmentGeneration < 1 ||
		connection == nil || connection.SessionConn == nil || connection.Dispatcher == nil {
		if connection != nil {
			_ = connection.Close()
		}
		return ErrInvalidBootstrapConnection
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	fail := func(cause error, reconcile bool) error {
		_ = connection.Close()
		if !reconcile {
			return cause
		}
		if err := c.reconcileFailedAdoption(ctx, identity, attachmentGeneration); err != nil {
			return errors.Join(cause, err)
		}
		return cause
	}

	if ctx == nil {
		return fail(ErrInvalidBootstrapConnection, true)
	}
	if err := ctx.Err(); err != nil {
		return fail(err, true)
	}

	record, err := c.repository.Get(ctx, identity.InstanceID)
	if err != nil {
		return fail(err, true)
	}
	if record.Identity != identity {
		return fail(ErrAttachmentIdentityMismatch, false)
	}
	if record.AttachmentGeneration != attachmentGeneration {
		return fail(ErrAttachmentGenerationMismatch, false)
	}
	if record.State != runtimeattachment.StateAuthenticated {
		return fail(ErrAttachmentNotAuthenticated, false)
	}
	if err := ctx.Err(); err != nil {
		return fail(err, true)
	}

	if err := c.owner.Adopt(identity, attachmentGeneration, connection); err != nil {
		// The owner closes every rejected connection. Reconcile the exact
		// durable generation unless the input itself was invalid (already
		// excluded above). A stale-generation rejection may coexist with a
		// newer in-memory owner entry; the CAS below cannot mutate that entry.
		if errors.Is(err, ErrInvalidBootstrapConnection) {
			return err
		}
		return fail(err, true)
	}
	return nil
}

// reconcileFailedAdoption marks the exact AUTHENTICATED attachment UNKNOWN
// after its unadopted transport has been closed. It never mutates a different
// identity, generation, or lifecycle state.
func (c *BootstrapSessionCoordinator) reconcileFailedAdoption(
	parent context.Context,
	identity runtimeattachment.RuntimeIdentity,
	attachmentGeneration int64,
) error {
	base := context.Background()
	if parent != nil {
		base = context.WithoutCancel(parent)
	}
	ctx, cancel := context.WithTimeout(base, failedAdoptionReconciliationTimeout)
	defer cancel()

	record, err := c.repository.Get(ctx, identity.InstanceID)
	if err != nil {
		return err
	}
	if record.Identity != identity {
		return ErrAttachmentIdentityMismatch
	}
	if record.AttachmentGeneration != attachmentGeneration {
		return ErrAttachmentGenerationMismatch
	}
	if record.State != runtimeattachment.StateAuthenticated {
		return ErrAttachmentNotAuthenticated
	}
	if _, ok := c.owner.Get(identity, attachmentGeneration); ok {
		// A previously adopted same-generation session remains authoritative;
		// failure of a replacement handoff must not invalidate it.
		return nil
	}

	next := record
	next.State = runtimeattachment.StateUnknown
	next.Revision++
	next.UpdatedAt = c.now().UTC()
	if next.UpdatedAt.Before(record.UpdatedAt) {
		next.UpdatedAt = record.UpdatedAt
	}
	if err := next.Validate(); err != nil {
		return err
	}
	return c.repository.CompareAndSwap(ctx, next, record.Revision)
}

// BeginRelease atomically claims cleanup for an exact attachment generation.
// The durable RELEASING transition and removal of the authenticated session are
// serialized with Adopt, so a replacement cannot slip in between disconnect
// detection and process cleanup.
func (c *BootstrapSessionCoordinator) BeginRelease(
	ctx context.Context,
	identity runtimeattachment.RuntimeIdentity,
	attachmentGeneration int64,
	expected *bootstraptransport.Connection,
) (bool, runtimeattachment.Record, error) {
	if c == nil || c.repository == nil || c.owner == nil || ctx == nil ||
		identity.Validate() != nil || attachmentGeneration < 1 {
		return false, runtimeattachment.Record{}, ErrInvalidBootstrapConnection
	}
	if err := ctx.Err(); err != nil {
		return false, runtimeattachment.Record{}, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	record, err := c.repository.Get(ctx, identity.InstanceID)
	if err != nil {
		return false, runtimeattachment.Record{}, err
	}
	if record.Identity != identity {
		return false, runtimeattachment.Record{}, ErrAttachmentIdentityMismatch
	}
	if record.AttachmentGeneration != attachmentGeneration {
		return false, runtimeattachment.Record{}, ErrAttachmentGenerationMismatch
	}

	switch record.State {
	case runtimeattachment.StateReleased:
		return true, record, nil
	case runtimeattachment.StateReleasing:
		if _, owned := c.owner.Get(identity, attachmentGeneration); owned {
			return false, record, nil
		}
		return true, record, nil
	case runtimeattachment.StateAuthenticated:
		current, owned := c.owner.Get(identity, attachmentGeneration)
		if !owned || expected == nil || current != expected {
			return false, record, nil
		}
	case runtimeattachment.StateUnknown:
		if _, owned := c.owner.Get(identity, attachmentGeneration); owned {
			return false, record, nil
		}
	default:
		return false, record, ErrRuntimeCleanupStateMismatch
	}

	if err := ctx.Err(); err != nil {
		return false, record, err
	}
	next := record
	next.State = runtimeattachment.StateReleasing
	next.Revision++
	next.UpdatedAt = c.now().UTC()
	if next.UpdatedAt.Before(record.UpdatedAt) {
		next.UpdatedAt = record.UpdatedAt
	}
	if err := next.Validate(); err != nil {
		return false, record, err
	}
	if err := c.repository.CompareAndSwap(ctx, next, record.Revision); err != nil {
		return false, record, err
	}
	if record.State == runtimeattachment.StateAuthenticated &&
		!c.owner.RemoveConnection(identity, attachmentGeneration, expected) {
		return false, next, ErrInvalidBootstrapConnection
	}
	return true, next, nil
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
