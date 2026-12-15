// Package credentiallifecycle coordinates durable credential ownership and
// runtime authorization. A single coordinator instance must be the exclusive
// writer of the supplied ledger and authorization projection.
package credentiallifecycle

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"strings"
	"time"

	"pride-host/authorization"
	"pride-host/credentialledger"
)

var (
	ErrInvalidDependency = errors.New("invalid credential lifecycle dependency")
	ErrInvalidRequest    = errors.New("invalid credential lifecycle request")
	ErrPayloadUnverified = errors.New("credential payload has not been verified")
	ErrInvalidProvisioningTTL = errors.New("invalid credential provisioning ttl")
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

// PayloadVerifier confirms that the exact Host-assigned reference has a
// durably persisted Module payload. It proves existence, never ownership.
type PayloadVerifier interface {
	VerifyCredential(context.Context, credentialledger.Key) error
}

// Coordinator serializes every ledger transition and authorization snapshot
// publication performed through this instance. The Host must construct exactly
// one coordinator for a ledger/authorizer pair and must not mutate either
// dependency independently.
type ProvisioningSession struct {
	CredentialRef string
	State credentialledger.State
	Handle string
	ExpiresAt time.Time
}

const MaxProvisioningTTL = credentialledger.MaxProvisioningAttemptTTL

type Coordinator struct {
	mu         sync.Mutex
	ledger     Ledger
	provisioningStore credentialledger.ProvisioningStore
	authorizer Authorizer
	deleter    PayloadDeleter
	verifier   PayloadVerifier
}

func New(ledger Ledger, authorizer Authorizer, deleter PayloadDeleter, verifier PayloadVerifier) (*Coordinator, error) {
	if ledger == nil || authorizer == nil || deleter == nil || verifier == nil {
		return nil, ErrInvalidDependency
	}
	provisioningStore, ok := ledger.(credentialledger.ProvisioningStore)
	if !ok {
		return nil, ErrInvalidDependency
	}
	return &Coordinator{ledger: ledger, provisioningStore: provisioningStore, authorizer: authorizer, deleter: deleter, verifier: verifier}, nil
}

// BeginProvisioning creates a pending ownership record and a short-lived,
// one-time bearer handle. Only the SHA-256 handle hash is persisted.
func (c *Coordinator) BeginProvisioning(ctx context.Context, key credentialledger.Key, ttl time.Duration) (ProvisioningSession, error) {
	if err := ctx.Err(); err != nil { return ProvisioningSession{}, err }
	if c == nil || !credentialledgerKeyValid(key) { return ProvisioningSession{}, ErrInvalidRequest }
	if ttl <= 0 || ttl > MaxProvisioningTTL { return ProvisioningSession{}, ErrInvalidProvisioningTTL }
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil { return ProvisioningSession{}, fmt.Errorf("generate credential provisioning handle: %w", err) }
	handle := base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256(raw)
	expiresAt := time.Now().UTC().Add(ttl)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.provisioningStore.CreatePendingWithAttempt(ctx, key, hash, expiresAt); err != nil {
		return ProvisioningSession{}, fmt.Errorf("reserve credential provisioning attempt: %w", err)
	}
	return ProvisioningSession{CredentialRef:key.CredentialRef,State:credentialledger.StatePending,Handle: handle, ExpiresAt: expiresAt}, nil
}

// BeginProvisioningIdempotent creates or resumes a pending attempt bound to
// a stable caller request ID. A replay returns the same credential reference
// and rotates the one-time handle hash without extending the original TTL.
func (c *Coordinator) BeginProvisioningIdempotent(ctx context.Context,key credentialledger.Key,ttl time.Duration,requestID string)(ProvisioningSession,error){
	if ctx==nil || c==nil || !credentialledgerKeyValid(key) || requestID=="" || len(requestID)>128 || strings.TrimSpace(requestID)!=requestID {
		return ProvisioningSession{},ErrInvalidRequest
	}
	if err:=ctx.Err();err!=nil{return ProvisioningSession{},err}
	if ttl<=0 || ttl>MaxProvisioningTTL{return ProvisioningSession{},ErrInvalidProvisioningTTL}
	store,ok:=c.provisioningStore.(credentialledger.IdempotentProvisioningStore)
	if !ok{return ProvisioningSession{},ErrInvalidDependency}
	raw:=make([]byte,32)
	if _,err:=rand.Read(raw);err!=nil{return ProvisioningSession{},fmt.Errorf("generate credential provisioning handle: %w",err)}
	handle:=base64.RawURLEncoding.EncodeToString(raw)
	handleHash:=sha256.Sum256(raw)
	clear(raw)
	requestHash:=sha256.Sum256([]byte(requestID))
	fingerprint:=sha256.Sum256([]byte(fmt.Sprintf("purpose=%d;ttl_seconds=%d",key.Purpose,int64(ttl/time.Second))))
	expiresAt:=time.Now().UTC().Add(ttl)
	c.mu.Lock()
	defer c.mu.Unlock()
	record,expiry,handleLive,err:=store.CreatePendingWithAttemptIdempotency(ctx,key,requestHash,fingerprint,handleHash,expiresAt)
	if err!=nil{return ProvisioningSession{},fmt.Errorf("reserve idempotent credential provisioning attempt: %w",err)}
	if !handleLive { handle = "" }
	return ProvisioningSession{CredentialRef:record.Key.CredentialRef,State:record.State,Handle:handle,ExpiresAt:expiry},nil
}

// validateProvisioningAttempt validates the exact pending tuple and one-time
// handle. Success is not normal Wrap/Unwrap authorization.
func (c *Coordinator) validateProvisioningAttempt(ctx context.Context, key credentialledger.Key, handle string) error {
	if err := ctx.Err(); err != nil { return err }
	if c == nil || !credentialledgerKeyValid(key) || handle == "" { return ErrInvalidRequest }
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.validateProvisioningAttemptLocked(ctx, key, handle)
}

func (c *Coordinator) validateProvisioningAttemptLocked(ctx context.Context, key credentialledger.Key, handle string) error {
	raw, err := base64.RawURLEncoding.DecodeString(handle)
	if err != nil || len(raw) != 32 { return credentialledger.ErrInvalidProvisioningAttempt }
	hash := sha256.Sum256(raw)
	record, err := c.ledger.Get(ctx, key)
	if err != nil { return err }
	if record.State != credentialledger.StatePending { return credentialledger.ErrInvalidProvisioningAttempt }
	_, err = c.provisioningStore.GetProvisioningAttempt(ctx, key, hash, time.Now().UTC())
	return err
}

func (c *Coordinator) invalidateProvisioningAttempt(ctx context.Context, key credentialledger.Key) error {
	return c.provisioningStore.InvalidateProvisioningAttempt(ctx, key)
}

// Activate changes a pending ownership record to active only after the
// authenticated Module adapter verifies the exact durable payload. The Module
// cannot activate ownership itself. If policy publication fails, the durable
// record remains active but runtime access stays fail-closed until Reconcile.
func (c *Coordinator) Activate(ctx context.Context, key credentialledger.Key, handle string) error {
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
		if err := c.validateProvisioningAttemptLocked(ctx, key, handle); err != nil {
			return fmt.Errorf("validate credential provisioning attempt: %w", err)
		}
		if err := c.verifier.VerifyCredential(ctx, key); err != nil {
			return fmt.Errorf("%w: %v", ErrPayloadUnverified, err)
		}
		if err := c.invalidateProvisioningAttempt(ctx, key); err != nil {
			return fmt.Errorf("invalidate credential provisioning attempt before activation: %w", err)
		}
		if _, err := c.ledger.Transition(ctx, key, credentialledger.StatePending, record.Revision, credentialledger.StateActive); err != nil {
			return fmt.Errorf("activate credential ownership: %w", err)
		}
	case credentialledger.StateActive:
		// Idempotent retry: republish the authoritative snapshot below.
	default:
		return credentialledger.ErrInvalidTransition
	}
	return c.publishSnapshot(ctx)
}

// ProvisioningStatus returns the durable ownership state for an exact key.
// Callers must derive installation and workload identity from an authenticated
// Host principal before invoking this method. It does not expose attempt handles
// or grant any credential-key capability.
func (c *Coordinator) ProvisioningStatus(ctx context.Context, key credentialledger.Key) (credentialledger.State, error) {
	if ctx == nil {
		return "", ErrInvalidRequest
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if c == nil || !credentialledgerKeyValid(key) {
		return "", ErrInvalidRequest
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	record, err := c.ledger.Get(ctx, key)
	if err != nil {
		return "", fmt.Errorf("get credential provisioning status: %w", err)
	}
	return record.State, nil
}

// Revoke persists revocation intent, withdraws runtime authorization, and
// deletes the payload only after both steps are complete. A failed deletion
// leaves a durable revoking tombstone that can be retried by Revoke or Reconcile.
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
	if err := c.invalidateProvisioningAttempt(ctx, key); err != nil {
		return fmt.Errorf("invalidate credential provisioning attempt before revocation: %w", err)
	}
	switch record.State {
	case credentialledger.StateActive, credentialledger.StatePending:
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

// Reconcile republishes the complete active authorization snapshot, aborts
// pending records without a live unexpired attempt, and retries revoking cleanup.
// A valid in-flight provisioning attempt is deliberately left untouched.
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
	expiredKeys, err := c.provisioningStore.ListAbandonedProvisioningRecords(ctx, time.Now().UTC())
	if err != nil { return fmt.Errorf("list abandoned pending credential provisioning records: %w", err) }
	for _, key := range expiredKeys {
		record, err := c.ledger.Get(ctx, key)
		if errors.Is(err, credentialledger.ErrNotFound) { continue }
		if err != nil { return fmt.Errorf("load abandoned pending credential ownership: %w", err) }
		if record.State != credentialledger.StatePending {
			if err := c.invalidateProvisioningAttempt(ctx, key); err != nil { return fmt.Errorf("invalidate stale provisioning attempt: %w", err) }
			continue
		}
		if err := c.invalidateProvisioningAttempt(ctx, key); err != nil { return fmt.Errorf("invalidate abandoned provisioning attempt: %w", err) }
		record, err = c.ledger.Transition(ctx, key, credentialledger.StatePending, record.Revision, credentialledger.StateRevoking)
		if err != nil { return fmt.Errorf("abort abandoned credential provisioning: %w", err) }
		if err := c.deleter.DeleteCredential(ctx, key); err != nil { return fmt.Errorf("delete abandoned provisioning payload: %w", err) }
		if _, err := c.ledger.Transition(ctx, key, credentialledger.StateRevoking, record.Revision, credentialledger.StateRevoked); err != nil { return fmt.Errorf("finalize abandoned provisioning cleanup: %w", err) }
	}
	records, err := c.ledger.List(ctx)
	if err != nil {
		return fmt.Errorf("list credential ownership for recovery: %w", err)
	}
	for _, record := range records {
		switch record.State {
		case credentialledger.StatePending, credentialledger.StateActive, credentialledger.StateRevoked:
			continue
		case credentialledger.StateRevoking:
			if err := c.invalidateProvisioningAttempt(ctx, record.Key); err != nil {
				return fmt.Errorf("invalidate revoking provisioning attempt: %w", err)
			}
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

// RecoverStartup must run once before the Host accepts credential operations.
// It first restores authorization from active ledger records, then aborts all
// pending records left by the previous Host runtime. Periodic workers must use
// Reconcile instead; calling RecoverStartup during live provisioning would
// intentionally abort in-flight pending records.
func (c *Coordinator) RecoverStartup(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c == nil {
		return ErrInvalidDependency
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.publishSnapshot(ctx); err != nil {
		return fmt.Errorf("publish startup credential authorization snapshot: %w", err)
	}
	records, err := c.ledger.List(ctx)
	if err != nil {
		return fmt.Errorf("list credential ownership for startup recovery: %w", err)
	}
	for _, record := range records {
		switch record.State {
		case credentialledger.StateActive, credentialledger.StateRevoked:
			continue
		case credentialledger.StatePending:
			if err := c.invalidateProvisioningAttempt(ctx, record.Key); err != nil {
				return fmt.Errorf("invalidate interrupted provisioning attempt: %w", err)
			}
			record, err = c.ledger.Transition(ctx, record.Key, credentialledger.StatePending, record.Revision, credentialledger.StateRevoking)
			if err != nil {
				return fmt.Errorf("abort interrupted credential provisioning: %w", err)
			}
			fallthrough
		case credentialledger.StateRevoking:
			if err := c.deleter.DeleteCredential(ctx, record.Key); err != nil {
				return fmt.Errorf("recover startup credential payload cleanup: %w", err)
			}
			if _, err := c.ledger.Transition(ctx, record.Key, credentialledger.StateRevoking, record.Revision, credentialledger.StateRevoked); err != nil {
				return fmt.Errorf("finalize startup credential recovery: %w", err)
			}
		default:
			return credentialledger.ErrInvalidRecord
		}
	}
	return nil
}

// publishSnapshot derives the full active grant set from the ledger. The
// caller must hold c.mu.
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
