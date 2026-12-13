// Package credentiallifecycle coordinates durable credential ownership and
// runtime authorization. A single coordinator instance must be the exclusive
// writer of the supplied ledger and authorization projection.
package credentiallifecycle

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"pride-host/authorization"
	"pride-host/credentialledger"
)

var (
	ErrInvalidDependency = errors.New("invalid credential lifecycle dependency")
	ErrInvalidRequest    = errors.New("invalid credential lifecycle request")
)

type Ledger interface {
	credentialledger.Store
}

type Authorizer interface {
	ReplaceGrants(context.Context, []authorization.Grant) error
}

// PayloadDeleter removes the Module-owned encrypted payload for an exact
// credential reference. DeleteCredential must be idempotent because recovery
// may retry it after a crash or uncertain completion.
type PayloadDeleter interface {
	DeleteCredential(context.Context, credentialledger.Key) error
}

// Coordinator serializes every ledger transition and authorization snapshot
// publication performed through this instance. The Host must construct exactly
// one coordinator for a ledger/authorizer pair and must not mutate either
// dependency independently.
type Coordinator struct {
	mu         sync.Mutex
	ledger     Ledger
	authorizer Authorizer
	deleter    PayloadDeleter
}

func New(ledger Ledger, authorizer Authorizer, deleter PayloadDeleter) (*Coordinator, error) {
	if ledger == nil || authorizer == nil || deleter == nil {
		return nil, ErrInvalidDependency
	}
	return &Coordinator{ledger: ledger, authorizer: authorizer, deleter: deleter}, nil
}

// Activate changes a pending ownership record to active and then publishes
// the ledger-derived authorization snapshot. If publication fails, the durable
// record remains active but runtime access stays fail-closed until Reconcile
// succeeds.
func (c *Coordinator) Activate(ctx context.Context, key credentialledger.Key) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c == nil || !credentialledgerKeyValid(key) {
		return ErrInvalidRequest
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	record, err := c.ledger.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("get credential ownership before activation: %w", err)
	}
	switch record.State {
	case credentialledger.StatePending:
		if _, err := c.ledger.Transition(ctx, key, credentialledger.StatePending, record.Revision, credentialledger.StateActive); err != nil {
			return fmt.Errorf("activate credential ownership: %w", err)
		}
	case credentialledger.StateActive:
		// Idempotent retry: republish the authoritative snapshot below.
	default:
		return credentialledger.ErrInvalidTransition
	}
	return c.publishSnapshot(ctx, nil)
}

// Revoke withdraws runtime authorization before it marks ownership as
// revoking, and deletes the payload only after the revoking transition is
// durable. A failed deletion leaves a durable revoking tombstone that can be
// retried by Revoke or Reconcile.
func (c *Coordinator) Revoke(ctx context.Context, key credentialledger.Key) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c == nil || !credentialledgerKeyValid(key) {
		return ErrInvalidRequest
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	record, err := c.ledger.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("get credential ownership before revocation: %w", err)
	}
	switch record.State {
	case credentialledger.StateActive, credentialledger.StatePending:
		// Persist revocation intent first. If the Host crashes before policy
		// publication, startup reconciliation sees revoking and cannot restore
		// this grant from a stale active snapshot.
		record, err = c.ledger.Transition(ctx, key, record.State, record.Revision, credentialledger.StateRevoking)
		if err != nil {
			return fmt.Errorf("mark credential ownership revoking: %w", err)
		}
		// Once revocation is durable, complete policy withdrawal even if the
		// caller cancels. Payload deletion still uses the caller context.
		if err := c.publishSnapshot(context.WithoutCancel(ctx)); err != nil {
			return fmt.Errorf("withdraw credential authorization: %w", err)
		}
	case credentialledger.StateRevoking:
		if err := c.publishSnapshot(ctx); err != nil {
			return fmt.Errorf("publish revoking credential snapshot: %w", err)
		}
	case credentialledger.StateRevoked:
		return c.publishSnapshot(ctx)
	default:
		return credentialledger.ErrInvalidRecord
	}

	if err := c.deleter.DeleteCredential(ctx, key); err != nil {
		return fmt.Errorf("delete revoked credential payload: %w", err)
	}
	if _, err := c.ledger.Transition(ctx, key, credentialledger.StateRevoking, record.Revision, credentialledger.StateRevoked); err != nil {
		return fmt.Errorf("finalize credential revocation: %w", err)
	}
	return nil
}

// Reconcile rebuilds runtime policy from durable active records, then completes
// interrupted pending/revoking cleanup. Pending records are treated as
// abandoned operations after Host startup and are safely driven to revoked.
// It is safe to call repeatedly.
func (c *Coordinator) Reconcile(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c == nil {
		return ErrInvalidDependency
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.publishSnapshot(ctx); err != nil {
		return fmt.Errorf("publish credential authorization snapshot: %w", err)
	}
	records, err := c.ledger.List(ctx)
	if err != nil {
		return fmt.Errorf("list credential ownership for recovery: %w", err)
	}
	for _, record := range records {
		switch record.State {
		case credentialledger.StateActive, credentialledger.StateRevoked:
			continue
		case credentialledger.StatePending:
			record, err = c.ledger.Transition(ctx, record.Key, credentialledger.StatePending, record.Revision, credentialledger.StateRevoking)
			if err != nil {
				return fmt.Errorf("recover pending credential ownership: %w", err)
			}
			fallthrough
		case credentialledger.StateRevoking:
			if err := c.deleter.DeleteCredential(ctx, record.Key); err != nil {
				return fmt.Errorf("recover credential payload cleanup: %w", err)
			}
			if _, err := c.ledger.Transition(ctx, record.Key, credentialledger.StateRevoking, record.Revision, credentialledger.StateRevoked); err != nil {
				return fmt.Errorf("finalize recovered credential revocation: %w", err)
			}
		default:
			return credentialledger.ErrInvalidRecord
		}
	}
	return nil
}

// publishSnapshot derives the full active grant set from the ledger. When
// exclude is non-nil, that exact key is omitted before a revocation transition.
// The caller must hold c.mu.
func (c *Coordinator) publishSnapshot(ctx context.Context) error {
	records, err := c.ledger.List(ctx)
	if err != nil {
		return err
	}
	grants := make([]authorization.Grant, 0, len(records))
	for _, record := range records {
		if record.State != credentialledger.StateActive {
			continue
		}
		grants = append(grants, authorization.Grant{
			InstallationID: record.InstallationID,
			WorkloadID:     record.WorkloadID,
			Purpose:        record.Purpose,
			CredentialRef:  record.CredentialRef,
		})
	}
	return c.authorizer.ReplaceGrants(ctx, grants)
}

func credentialledgerKeyValid(key credentialledger.Key) bool {
	return key.InstallationID != "" && key.WorkloadID != "" &&
		key.Purpose != 0 && key.CredentialRef != ""
}
