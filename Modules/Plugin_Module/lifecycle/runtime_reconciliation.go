package lifecycle

import (
	"context"
	"errors"

	"pride-plugin-module/domain"
)

var ErrRuntimeReconciliationLimit = errors.New("runtime reconciliation limit exceeded")

const MaxRuntimeInstancesPerStartup = 1000

// RuntimeIdentityRepository exposes the durable identities that must be
// revalidated before lifecycle mutation services become available.
type RuntimeIdentityRepository interface {
	ListRuntimeIdentities(context.Context) ([]RuntimeIdentity, error)
	// ReconcileRuntimeObservation atomically persists the observation for the
	// exact identity. A confirmed Stopped result also clears that identity and
	// resets runtime intent; all other observations preserve the identity.
	ReconcileRuntimeObservation(context.Context, RuntimeIdentity, domain.RuntimeObservation) error
}
