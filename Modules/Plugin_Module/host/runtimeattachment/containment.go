package runtimeattachment

import (
	"context"
	"errors"
	"time"
)

// ContainmentEvidenceState is a deliberately small cross-platform contract.
// Platform adapters must return UNKNOWN unless they can obtain a fresh,
// supervisor-owned observation of the relevant runtime boundaries.
type ContainmentEvidenceState string

const (
	ContainmentEmpty     ContainmentEvidenceState = "EMPTY"
	ContainmentPopulated ContainmentEvidenceState = "POPULATED"
	ContainmentUnknown   ContainmentEvidenceState = "UNKNOWN"
)

// ContainmentSnapshot is a point-in-time observation. RuntimeBoundary covers
// the Host-owned outer runtime subtree; PayloadBoundary covers the
// Bootstrap-owned payload subtree. Both must be EMPTY before release.
type ContainmentSnapshot struct {
	RuntimeBoundary ContainmentEvidenceState
	PayloadBoundary ContainmentEvidenceState
	ObservedAt      time.Time
}

// ContainmentEvidencePort resolves the durable record to its supervisor-owned
// containment boundary and takes a fresh read-only snapshot. It must not infer
// emptiness from process identity, PID lists, or stale cached observations.
type ContainmentEvidencePort interface {
	InspectContainment(context.Context, Record) (ContainmentSnapshot, error)
}

var ErrContainmentEvidenceRequired = errors.New("verified empty runtime containment evidence is required")

// RequireEmptyContainment rejects missing, stale-by-contract, populated, or
// ambiguous evidence. Adapters own the freshness guarantee; ObservedAt makes
// absence of an actual observation explicit at this boundary.
func RequireEmptyContainment(snapshot ContainmentSnapshot) error {
	if snapshot.ObservedAt.IsZero() ||
		snapshot.RuntimeBoundary != ContainmentEmpty ||
		snapshot.PayloadBoundary != ContainmentEmpty {
		return ErrContainmentEvidenceRequired
	}
	return nil
}


// ContainmentBindingRevoker invalidates durable platform containment authority
// after fresh process-absence and recursive-empty evidence has been established.
// Implementations must validate the exact attachment identity and Host session.
type ContainmentBindingRevoker interface {
	RevokeAfterContainmentEmpty(context.Context, Record) error
}
