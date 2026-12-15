// Package credentialledger stores Host-owned credential ownership records.
// It contains authorization metadata only; secret payloads and key material
// belong to their respective cryptographic stores.
package credentialledger

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"pride-host/credentialkeys"
)

var (
	ErrNotFound          = errors.New("credential ownership record not found")
	ErrConflict           = errors.New("credential ownership revision conflict")
	ErrInvalidRecord      = errors.New("invalid credential ownership record")
	ErrInvalidTransition  = errors.New("invalid credential ownership state transition")
	ErrProvisioningAttemptNotFound = errors.New("credential provisioning attempt not found")
	ErrProvisioningAttemptExpired = errors.New("credential provisioning attempt expired")
	ErrProvisioningAttemptInvalidated = errors.New("credential provisioning attempt invalidated")
	ErrInvalidProvisioningAttempt = errors.New("invalid credential provisioning attempt")
	ErrProvisioningIdempotencyConflict = errors.New("credential provisioning idempotency conflict")
)

type State string

const MaxProvisioningAttemptTTL = 10 * time.Minute

const (
	StatePending  State = "pending"
	StateActive   State = "active"
	StateRevoking State = "revoking"
	StateRevoked  State = "revoked"
)

type Key struct {
	InstallationID string
	WorkloadID     string
	Purpose        uint32
	CredentialRef  string
}

type Record struct {
	Key
	State     State
	Revision  int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Store is the durable source of truth. Runtime authorization is derived from
// records returned by this interface and must never mutate it independently.
type Store interface {
	CreatePending(context.Context, Key) (Record, error)
	Get(context.Context, Key) (Record, error)
	List(context.Context) ([]Record, error)
	Transition(context.Context, Key, State, int64, State) (Record, error)
}

func validKey(key Key) bool {
	return validIdentifier(key.InstallationID, 256) &&
		validIdentifier(key.WorkloadID, 256) &&
		key.Purpose == credentialkeys.PurposeAICredentialStorage &&
		validIdentifier(key.CredentialRef, 65535)
}

func validIdentifier(value string, maxBytes int) bool {
	return value != "" && len(value) <= maxBytes && utf8.ValidString(value) &&
		strings.TrimSpace(value) == value && !strings.ContainsRune(value, 0)
}

func validState(state State) bool {
	switch state {
	case StatePending, StateActive, StateRevoking, StateRevoked:
		return true
	default:
		return false
	}
}

func validTransition(from, to State) bool {
	switch from {
	case StatePending:
		return to == StateActive || to == StateRevoking
	case StateActive:
		return to == StateRevoking
	case StateRevoking:
		return to == StateRevoked
	default:
		return false
	}
}


// ProvisioningAttemptState describes whether the short-lived Host-issued
// provisioning capability may still be used.
type ProvisioningAttemptState string

const (
	ProvisioningAttemptActive ProvisioningAttemptState = "active"
	ProvisioningAttemptInvalidated ProvisioningAttemptState = "invalidated"
)

// ProvisioningAttempt contains no bearer secret. HandleHash is SHA-256 of a
// cryptographically random handle returned once to the trusted caller.
type ProvisioningAttempt struct {
	Key Key
	HandleHash [32]byte
	State ProvisioningAttemptState
	CreatedAt time.Time
	ExpiresAt time.Time
	UpdatedAt time.Time
}

// ProvisioningStore persists the bounded authority used only during initial
// credential payload creation. Implementations must atomically create the
// pending ownership record and its attempt.
type ProvisioningStore interface {
	CreatePendingWithAttempt(context.Context, Key, [32]byte, time.Time) (Record, error)
	GetProvisioningAttempt(context.Context, Key, [32]byte, time.Time) (ProvisioningAttempt, error)
	InvalidateProvisioningAttempt(context.Context, Key) error
	ListAbandonedProvisioningRecords(context.Context, time.Time) ([]Key, error)
	ClaimProvisioningWrap(context.Context, Key, [32]byte, time.Time, string, [32]byte) error
}


// IdempotentProvisioningStore binds a caller-generated request digest to one
// Host-issued credential reference. Replays rotate the one-time handle hash
// while preserving the original expiry; raw request IDs and handles are never
// stored.
type IdempotentProvisioningStore interface {
	CreatePendingWithAttemptIdempotency(context.Context, Key, [32]byte, [32]byte, [32]byte, time.Time) (Record, time.Time, bool, error)
}
