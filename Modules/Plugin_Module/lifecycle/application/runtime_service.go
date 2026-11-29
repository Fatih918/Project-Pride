package application

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
)

const (
	defaultRuntimeStartTimeout     = 30 * time.Second
	defaultRuntimeStopTimeout      = 5 * time.Second
	defaultRuntimeTerminateTimeout = 5 * time.Second

	failureRuntimeStart          = "RUNTIME_START_FAILED"
	failureRuntimeStop           = "RUNTIME_STOP_FAILED"
	failureRuntimeOutcomeUnknown = "RUNTIME_OUTCOME_UNKNOWN"
	failureRuntimeCommit         = "RUNTIME_STATE_COMMIT_FAILED"
	failureRuntimeAuthorization  = "RUNTIME_AUTHORIZATION_FAILED"
)

type RuntimeService struct {
	targets       lifecycle.RuntimeTargetResolver
	instanceIDs   lifecycle.RuntimeInstanceIDGenerator
	authorization lifecycle.AuthorizationPort
	repository    lifecycle.LifecycleRepository
	runtime       lifecycle.RuntimePort
	startTimeout  time.Duration
	stopTimeout   time.Duration
	killTimeout   time.Duration
	now           func() time.Time
}

func NewRuntimeService(
	targets lifecycle.RuntimeTargetResolver,
	instanceIDs lifecycle.RuntimeInstanceIDGenerator,
	authorization lifecycle.AuthorizationPort,
	repository lifecycle.LifecycleRepository,
	runtime lifecycle.RuntimePort,
) (*RuntimeService, error) {
	if targets == nil || instanceIDs == nil || authorization == nil || repository == nil || runtime == nil {
		return nil, ErrMissingPort
	}
	return &RuntimeService{
		targets: targets, instanceIDs: instanceIDs, authorization: authorization,
		repository: repository, runtime: runtime,
		startTimeout: defaultRuntimeStartTimeout,
		stopTimeout:  defaultRuntimeStopTimeout,
		killTimeout:  defaultRuntimeTerminateTimeout,
		now:          func() time.Time { return time.Now().UTC() },
	}, nil
}

// Execute performs an explicit Start or Stop against the exact immutable
// runtime identity. Runtime intent/observation and operation success are
// committed atomically after the RuntimePort confirms the outcome.
func (s *RuntimeService) Execute(ctx context.Context, request Request) (result Result, returnErr error) {
	if err := validateRuntimeRequest(request); err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	if existing, err := s.repository.GetOperation(ctx, request.OperationID); err == nil {
		if !sameRequestIdentity(existing, request) {
			return Result{}, lifecycle.ErrOperationIDConflict
		}
		if err := existing.Validate(); err != nil {
			return Result{}, fmt.Errorf("validate existing runtime operation: %w", err)
		}
		return replayResult(existing)
	} else if !errors.Is(err, lifecycle.ErrOperationNotFound) {
		return Result{}, fmt.Errorf("read existing runtime operation: %w", err)
	}

	var previousIdentity lifecycle.RuntimeIdentity
	hasPreviousIdentity := false
	if request.Action == domain.LifecycleActionStop {
		identity, err := s.repository.GetRuntimeIdentity(ctx, request.PluginID)
		if err == nil {
			previousIdentity, hasPreviousIdentity = identity, true
		} else if !errors.Is(err, lifecycle.ErrRuntimeInstanceNotFound) {
			return Result{}, fmt.Errorf("read runtime identity before Stop: %w", err)
		}
	}

	version := ""
	if hasPreviousIdentity {
		version = previousIdentity.Artifact.PluginVersion
	}
	target, err := s.targets.ResolveRuntimeTarget(ctx, request.PluginID, version)
	if err != nil {
		return Result{}, fmt.Errorf("resolve immutable runtime target: %w", err)
	}
	if err := target.Validate(); err != nil || target.Target.PluginID != request.PluginID {
		return Result{}, fmt.Errorf("%w: invalid runtime target", ErrInvalidRequest)
	}
	if request.Action == domain.LifecycleActionStart {
		if err := target.ValidateForStart(); err != nil {
			return Result{}, fmt.Errorf("%w: invalid runtime launch configuration", ErrInvalidRequest)
		}
	}
	if hasPreviousIdentity && (target.Target.PluginVersion != previousIdentity.Artifact.PluginVersion ||
		target.ArtifactSHA256 != previousIdentity.Artifact.SHA256) {
		return Result{}, lifecycle.ErrRuntimeIdentityMismatch
	}

	operation := domain.LifecycleOperation{
		OperationID: request.OperationID, PrincipalID: request.PrincipalID,
		PluginID: request.PluginID, PluginVersion: target.Target.PluginVersion,
		Action: request.Action, Phase: domain.LifecycleOperationPhaseRequested,
		CreatedAt: s.now().UTC(), UpdatedAt: s.now().UTC(),
	}
	if request.Action == domain.LifecycleActionStart {
		instanceID, err := s.instanceIDs.NewRuntimeInstanceID(ctx)
		if err != nil {
			return Result{}, fmt.Errorf("generate runtime instance identity: %w", err)
		}
		identity := lifecycle.RuntimeIdentity{
			InstanceID: instanceID,
			Artifact: lifecycle.RuntimeArtifact{
				PluginID: request.PluginID, PluginVersion: target.Target.PluginVersion,
				SHA256: target.ArtifactSHA256,
			},
		}
		if err := identity.Validate(); err != nil {
			return Result{}, fmt.Errorf("validate generated runtime identity: %w", err)
		}
		operation.RuntimeInstanceID = identity.InstanceID
		operation.RuntimeArtifactSHA256 = identity.Artifact.SHA256
	} else if request.Action == domain.LifecycleActionStop && hasPreviousIdentity {
		operation.RuntimeInstanceID = previousIdentity.InstanceID
		operation.RuntimeArtifactSHA256 = previousIdentity.Artifact.SHA256
	}

	reservation, err := s.repository.ReserveOperation(ctx, operation, requestFingerprint(request))
	if err != nil {
		return Result{}, fmt.Errorf("reserve runtime lifecycle operation: %w", err)
	}
	if err := reservation.Validate(); err != nil {
		return Result{}, fmt.Errorf("validate runtime operation reservation: %w", err)
	}
	if !sameRequestIdentity(reservation.Operation, request) {
		return Result{}, lifecycle.ErrOperationIDConflict
	}
	if reservation.Existing {
		return replayResult(reservation.Operation)
	}
	if !sameOperationIdentity(reservation.Operation, operation) {
		return Result{}, lifecycle.ErrOperationIDConflict
	}

	lease := reservation.Lease
	defer func() {
		if err := s.repository.ReleaseLease(context.WithoutCancel(ctx), request.OperationID, lease); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("release runtime lifecycle lease: %w", err))
		}
	}()

	fail := func(code string, cause error) error {
		if err := s.repository.FailOperation(context.WithoutCancel(ctx), request.OperationID, lease, code); err != nil {
			return errors.Join(cause, fmt.Errorf("record runtime operation failure: %w", err))
		}
		return cause
	}
	recover := func(code string, cause error) error {
		if err := s.repository.MarkRecoveryRequired(context.WithoutCancel(ctx), request.OperationID, lease, code); err != nil {
			return errors.Join(cause, fmt.Errorf("mark runtime operation recovery required: %w", err))
		}
		return errors.Join(lifecycle.ErrRecoveryRequired, cause)
	}

	var activeIdentity *lifecycle.RuntimeIdentity
	if request.Action == domain.LifecycleActionStop {
		identity, identityErr := s.repository.GetRuntimeIdentity(ctx, request.PluginID)
		if identityErr == nil {
			if identity.Artifact.PluginVersion != operation.PluginVersion ||
				identity.Artifact.SHA256 != target.ArtifactSHA256 {
				return Result{}, recover(failureRuntimeOutcomeUnknown, lifecycle.ErrRuntimeIdentityMismatch)
			}
			if err := s.repository.BindRuntimeIdentity(ctx, request.OperationID, lease, identity); err != nil {
				if errors.Is(err, lifecycle.ErrOperationIDConflict) || errors.Is(err, lifecycle.ErrInvalidTransition) {
					return Result{}, recover(failureRuntimeOutcomeUnknown, err)
				}
				return Result{}, fail(failureRuntimeStop, err)
			}
			operation.RuntimeInstanceID = identity.InstanceID
			operation.RuntimeArtifactSHA256 = identity.Artifact.SHA256
			activeIdentity = &identity
		} else if !errors.Is(identityErr, lifecycle.ErrRuntimeInstanceNotFound) {
			return Result{}, fail(failureRuntimeStop, fmt.Errorf("read runtime identity under lease: %w", identityErr))
		}
	}

	record, recordErr := s.repository.GetLifecycleRecord(ctx, request.PluginID)
	if recordErr != nil && !errors.Is(recordErr, lifecycle.ErrLifecycleRecordNotFound) {
		return Result{}, fail(failureRuntimeStart, fmt.Errorf("read lifecycle state: %w", recordErr))
	}
	hasPriorStart, historyErr := s.repository.HasPriorRuntimeStart(ctx, request.PluginID, request.OperationID)
	if historyErr != nil {
		return Result{}, fail(failureRuntimeStart, historyErr)
	}
	if request.Action == domain.LifecycleActionStart {
		if recordErr == nil && record.RuntimeObservation == domain.RuntimeObservationRunning {
			if _, err := s.repository.GetRuntimeIdentity(ctx, request.PluginID); err == nil {
				return Result{}, fail(failureRuntimeStart, lifecycle.ErrPluginOperationConflict)
			} else if !errors.Is(err, lifecycle.ErrRuntimeInstanceNotFound) {
				return Result{}, fail(failureRuntimeStart, err)
			}
			return Result{}, recover(failureRuntimeOutcomeUnknown, lifecycle.ErrRuntimeOutcomeUnknown)
		}
		if recordErr == nil && (record.RuntimeIntent == domain.RuntimeIntentStarted ||
			record.RuntimeObservation == domain.RuntimeObservationStarting ||
			record.RuntimeObservation == domain.RuntimeObservationStopping ||
			(hasPriorStart && record.RuntimeObservation != domain.RuntimeObservationStopped)) {
			return Result{}, recover(failureRuntimeOutcomeUnknown, lifecycle.ErrRuntimeOutcomeUnknown)
		}
		observationEligible := record.RuntimeObservation == domain.RuntimeObservationStopped ||
			(record.RuntimeObservation == domain.RuntimeObservationFailed && !hasPriorStart) ||
			(record.RuntimeObservation == domain.RuntimeObservationUnknown && !hasPriorStart)
		if recordErr != nil || record.DesiredState != domain.LifecycleDesiredStateEnabled ||
			record.SelectedVersion != operation.PluginVersion || !observationEligible {
			return Result{}, fail(failureRuntimeStart, lifecycle.ErrInvalidTransition)
		}
		if _, err := s.repository.GetRuntimeIdentity(ctx, request.PluginID); err == nil {
			return Result{}, recover(failureRuntimeOutcomeUnknown, lifecycle.ErrRuntimeIdentityMismatch)
		} else if !errors.Is(err, lifecycle.ErrRuntimeInstanceNotFound) {
			return Result{}, fail(failureRuntimeStart, err)
		}
	} else if activeIdentity == nil && recordErr == nil &&
		(record.RuntimeObservation == domain.RuntimeObservationRunning ||
			record.RuntimeObservation == domain.RuntimeObservationStarting ||
			record.RuntimeObservation == domain.RuntimeObservationStopping ||
			record.RuntimeIntent == domain.RuntimeIntentStarted ||
			(record.RuntimeObservation == domain.RuntimeObservationUnknown && hasPriorStart)) {
		return Result{}, recover(failureRuntimeOutcomeUnknown, lifecycle.ErrRuntimeOutcomeUnknown)
	}

	decision, err := s.authorization.AuthorizeLifecycle(ctx, lifecycle.AuthorizationRequest{
		RequestID: request.OperationID, PrincipalID: request.PrincipalID,
		Action: request.Action, PluginID: request.PluginID,
		PluginVersion: operation.PluginVersion,
		PermissionIDs: append([]string(nil), target.Target.PermissionIDs...),
	})
	if err != nil {
		return Result{}, fail(failureRuntimeAuthorization, fmt.Errorf("%w: %v", lifecycle.ErrAuthorizationUnavailable, err))
	}
	if err := decision.Validate(); err != nil {
		return Result{}, fail(failureRuntimeAuthorization, fmt.Errorf("%w: invalid decision", lifecycle.ErrAuthorizationUnavailable))
	}
	if err := s.repository.RecordAuthorization(ctx, request.OperationID, lease, decision); err != nil {
		return Result{}, fail(failureRuntimeAuthorization, err)
	}
	if !decision.Allowed {
		return Result{}, fail(failureAuthorizationDenied, lifecycle.ErrAuthorizationDenied)
	}
	if err := s.repository.BeginApply(ctx, request.OperationID, lease); err != nil {
		if errors.Is(err, lifecycle.ErrLeaseLost) {
			return Result{}, err
		}
		return Result{}, fail(failureBeginApply, err)
	}

	if request.Action == domain.LifecycleActionStart {
		identity := lifecycle.RuntimeIdentity{
			InstanceID: operation.RuntimeInstanceID,
			Artifact: lifecycle.RuntimeArtifact{
				PluginID: operation.PluginID, PluginVersion: operation.PluginVersion,
				SHA256: operation.RuntimeArtifactSHA256,
			},
		}
		startRequest := lifecycle.RuntimeStartRequest{
			OperationID: request.OperationID, Identity: identity,
			ConfigurationRef:    target.ConfigurationRef,
			IsolationProfileRef: target.IsolationProfileRef,
		}
		if err := startRequest.Validate(); err != nil {
			return Result{}, fail(failureRuntimeStart, err)
		}
		startCtx, cancel := context.WithTimeout(ctx, s.startTimeout)
		instance, startErr := s.runtime.Start(startCtx, startRequest)
		startContextErr := startCtx.Err()
		cancel()
		if startErr == nil && startContextErr != nil {
			return Result{}, recover(failureRuntimeOutcomeUnknown, startContextErr)
		}
		if startErr != nil {
			if runtimeOutcomeUnknown(startErr, ctx) {
				return Result{}, recover(failureRuntimeOutcomeUnknown, startErr)
			}
			return Result{}, fail(failureRuntimeStart, startErr)
		}
		if err := instance.ValidateFor(startRequest); err != nil {
			return Result{}, recover(failureRuntimeOutcomeUnknown, err)
		}
		committed, err := s.repository.CommitRuntimeState(ctx, request.OperationID, lease,
			domain.RuntimeIntentStarted, domain.RuntimeObservationRunning, &identity)
		if err != nil {
			if errors.Is(err, lifecycle.ErrLeaseLost) {
				return Result{}, err
			}
			return Result{}, recover(failureRuntimeCommit, err)
		}
		return s.runtimeSuccess(operation, decision, committed), nil
	}

	if activeIdentity != nil {
		stopRequest := lifecycle.RuntimeStopRequest{OperationID: request.OperationID, Identity: *activeIdentity}
		if err := stopRequest.Validate(); err != nil {
			return Result{}, fail(failureRuntimeStop, err)
		}
		stopCtx, cancel := context.WithTimeout(ctx, s.stopTimeout)
		observation, stopErr := s.runtime.Stop(stopCtx, stopRequest)
		cancel()
		if stopErr != nil {
			if isStopTimeout(stopErr, ctx) {
				terminateRequest := lifecycle.RuntimeTerminateRequest{OperationID: request.OperationID, Identity: *activeIdentity}
				if err := terminateRequest.Validate(); err != nil {
					return Result{}, recover(failureRuntimeOutcomeUnknown, err)
				}
				killCtx, killCancel := context.WithTimeout(context.WithoutCancel(ctx), s.killTimeout)
				observation, stopErr = s.runtime.Terminate(killCtx, terminateRequest)
				killCancel()
			}
			if stopErr != nil {
				if runtimeOutcomeUnknown(stopErr, ctx) {
					return Result{}, recover(failureRuntimeOutcomeUnknown, stopErr)
				}
				return Result{}, fail(failureRuntimeStop, stopErr)
			}
		}
		if observation != domain.RuntimeObservationStopped {
			return Result{}, recover(failureRuntimeOutcomeUnknown, lifecycle.ErrInvalidRuntimeResult)
		}
	}

	committed, err := s.repository.CommitRuntimeState(ctx, request.OperationID, lease,
		domain.RuntimeIntentStopped, domain.RuntimeObservationStopped, activeIdentity)
	if err != nil {
		if errors.Is(err, lifecycle.ErrLeaseLost) {
			return Result{}, err
		}
		if errors.Is(err, lifecycle.ErrRecoveryRequired) {
			return Result{}, recover(failureRuntimeOutcomeUnknown, err)
		}
		return Result{}, fail(failureRuntimeCommit, err)
	}
	return s.runtimeSuccess(operation, decision, committed), nil
}

func (s *RuntimeService) runtimeSuccess(operation domain.LifecycleOperation, decision lifecycle.AuthorizationDecision, record domain.LifecycleRecord) Result {
	operation.Phase = domain.LifecycleOperationPhaseSucceeded
	operation.DecisionID = decision.DecisionID
	operation.PolicyRevision = decision.PolicyRevision
	operation.EvaluatedAt = decision.EvaluatedAt
	operation.ReasonCode = decision.ReasonCode
	operation.UpdatedAt = s.now().UTC()
	return Result{Operation: operation, Record: record, HasRecord: true}
}

func validateRuntimeRequest(request Request) error {
	if strings.TrimSpace(request.OperationID) == "" || len(request.OperationID) > 128 ||
		strings.TrimSpace(request.PrincipalID) == "" || len(request.PrincipalID) > 128 ||
		strings.TrimSpace(string(request.PluginID)) == "" || len(string(request.PluginID)) > 256 ||
		(request.Action != domain.LifecycleActionStart && request.Action != domain.LifecycleActionStop) {
		return ErrInvalidRequest
	}
	return nil
}

func runtimeOutcomeUnknown(err error, parent context.Context) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		parent.Err() != nil {
		return true
	}
	var failure lifecycle.RuntimeFailure
	if errors.As(err, &failure) {
		return !failure.Valid() || failure.Code == lifecycle.RuntimeFailureOutcomeUnknown
	}
	return false
}

func isStopTimeout(err error, parent context.Context) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var failure lifecycle.RuntimeFailure
	return errors.As(err, &failure) && failure.Valid() &&
		failure.Code == lifecycle.RuntimeFailureStopTimedOut && parent.Err() == nil
}
