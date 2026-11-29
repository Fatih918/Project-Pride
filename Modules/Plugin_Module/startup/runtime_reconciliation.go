package startup

import (
	"context"
	"errors"
	"fmt"
	"time"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
)

const defaultRuntimeObserveTimeout = 5 * time.Second

var ErrRuntimeReconciliationRequired = errors.New("runtime state requires reconciliation")

// RuntimeStateReconciler re-attaches to persisted opaque identities and
// confirms the worker state before lifecycle commands are exposed.
type RuntimeStateReconciler struct {
	repository lifecycle.RuntimeIdentityRepository
	runtime    lifecycle.RuntimePort
	timeout    time.Duration
}

func NewRuntimeStateReconciler(
	repository lifecycle.RuntimeIdentityRepository,
	runtime lifecycle.RuntimePort,
) (*RuntimeStateReconciler, error) {
	if repository == nil || runtime == nil {
		return nil, ErrMissingDependency
	}
	return &RuntimeStateReconciler{
		repository: repository,
		runtime:    runtime,
		timeout:    defaultRuntimeObserveTimeout,
	}, nil
}

// Reconcile never starts or stops a Plugin. It only observes exact persisted
// identities. Startup remains fail-closed unless each instance is confirmed
// Running or Stopped.
func (r *RuntimeStateReconciler) Reconcile(ctx context.Context) error {
	if r == nil || r.repository == nil || r.runtime == nil || r.timeout <= 0 {
		return ErrMissingDependency
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	identities, err := r.repository.ListRuntimeIdentities(ctx)
	if err != nil {
		return fmt.Errorf("list persisted runtime identities: %w", err)
	}
	if len(identities) > lifecycle.MaxRuntimeInstancesPerStartup {
		return lifecycle.ErrRuntimeReconciliationLimit
	}

	var reconciliationErrors []error
	for _, identity := range identities {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(reconciliationErrors, err)...)
		}
		if err := identity.Validate(); err != nil {
			return errors.Join(append(reconciliationErrors, fmt.Errorf("invalid persisted runtime identity: %w", err))...)
		}

		observeCtx, cancel := context.WithTimeout(ctx, r.timeout)
		observation, observeErr := r.runtime.Observe(observeCtx, lifecycle.RuntimeObserveRequest{Identity: identity})
		contextErr := observeCtx.Err()
		cancel()
		if observeErr != nil || contextErr != nil {
			if observeErr == nil {
				observeErr = contextErr
			}
			if persistErr := r.repository.ReconcileRuntimeObservation(ctx, identity, domain.RuntimeObservationUnknown); persistErr != nil {
				reconciliationErrors = append(reconciliationErrors, fmt.Errorf("persist unknown runtime state for Plugin %s: %w", identity.Artifact.PluginID, persistErr))
			}
			reconciliationErrors = append(reconciliationErrors, fmt.Errorf("observe runtime for Plugin %s: %w", identity.Artifact.PluginID, observeErr))
			continue
		}
		if !observation.Valid() {
			observation = domain.RuntimeObservationUnknown
		}
		if persistErr := r.repository.ReconcileRuntimeObservation(ctx, identity, observation); persistErr != nil {
			reconciliationErrors = append(reconciliationErrors, fmt.Errorf("persist runtime observation for Plugin %s: %w", identity.Artifact.PluginID, persistErr))
			continue
		}
		if observation != domain.RuntimeObservationRunning && observation != domain.RuntimeObservationStopped {
			reconciliationErrors = append(reconciliationErrors, fmt.Errorf("%w: Plugin %s reported %s", ErrRuntimeReconciliationRequired, identity.Artifact.PluginID, runtimeObservationName(observation)))
		}
	}
	return errors.Join(reconciliationErrors...)
}

func runtimeObservationName(observation domain.RuntimeObservation) string {
	switch observation {
	case domain.RuntimeObservationUnknown:
		return "UNKNOWN"
	case domain.RuntimeObservationStarting:
		return "STARTING"
	case domain.RuntimeObservationStopping:
		return "STOPPING"
	case domain.RuntimeObservationFailed:
		return "FAILED"
	default:
		return "INVALID"
	}
}
