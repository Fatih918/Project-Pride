package runtimeprocess

import (
	"context"
	"errors"
	"fmt"
	"runtime"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
)

// WorkerPreparationPort is supplied by the host. It resolves the opaque
// configuration/isolation references, creates a private runtime workspace,
// prepares the verified executable, and creates the OS-authenticated IPC
// listener before the process is launched. It must not expose secrets through
// LaunchRequest or the worker environment.
type WorkerPreparationPort interface {
	PrepareWorker(context.Context, lifecycle.RuntimeStartRequest) (LaunchRequest, IPCListener, error)
	ReleaseWorker(context.Context, lifecycle.RuntimeIdentity) error
}

// WorkerLaunchBoundaryProvider supplies a Host-owned, pre-created OS boundary
// for a prepared worker. Implementations must resolve boundary resources from
// trusted Host state and must not accept paths or descriptors from Plugin data.
type WorkerLaunchBoundaryProvider interface {
	PrepareLaunchBoundary(context.Context, lifecycle.RuntimeStartRequest, LaunchRequest) (ProcessLaunchBoundary, error)
}

// OperationScopedWorkerReleaser lets Host preparation adapters release only
// resources created for the exact Runtime Start operation. It prevents a
// failed retry from revoking a different operation's existing binding.
type OperationScopedWorkerReleaser interface {
	ReleaseWorkerForOperation(context.Context, lifecycle.RuntimeIdentity, string) error
}

// WorkerLaunchCommitter releases preparation-only bookkeeping once the
// supervisor has accepted ownership of the launched process and its boundary.
type WorkerLaunchCommitter interface {
	CommitWorkerLaunch(context.Context, lifecycle.RuntimeIdentity, string) error
}

// RuntimeActivationAuthorizer is a host-owned security gate. It must verify
// that the selected platform profile can establish both required nested
// containment boundaries and all mandatory authority/resource restrictions
// before allowing a Plugin runtime to start. Implementations must fail closed.
type RuntimeActivationAuthorizer interface {
	AuthorizeRuntimeActivation(context.Context, lifecycle.RuntimeStartRequest) error
}

var (
	ErrRuntimeActivationNotAuthorized    = errors.New("runtime activation is not authorized by the platform containment profile")
	ErrWorkerPreparationCleanupUncertain = errors.New("worker preparation cleanup could not be proven complete")
)

type denyRuntimeActivation struct{}

func (denyRuntimeActivation) AuthorizeRuntimeActivation(context.Context, lifecycle.RuntimeStartRequest) error {
	return ErrRuntimeActivationNotAuthorized
}

// RuntimePortAdapter composes the process supervisor with the Module's
// SDK-neutral RuntimePort. Runtime activation is denied unless a host-owned
// containment authorizer is explicitly supplied.
type RuntimePortAdapter struct {
	supervisor  *Supervisor
	preparation WorkerPreparationPort
	authorizer  RuntimeActivationAuthorizer
}

// NewRuntimePortAdapter constructs a fail-closed adapter. It supports
// observation and cleanup of already-owned processes, but cannot start new
// Plugin runtimes until a reviewed platform containment authorizer is supplied.
func NewRuntimePortAdapter(supervisor *Supervisor, preparation WorkerPreparationPort) (*RuntimePortAdapter, error) {
	return NewRuntimePortAdapterWithAuthorizer(supervisor, preparation, denyRuntimeActivation{})
}

// NewRuntimePortAdapterWithAuthorizer constructs an adapter with an explicit
// host-owned activation policy. The authorizer is called before worker
// preparation, process creation, or IPC listener creation.
func NewRuntimePortAdapterWithAuthorizer(
	supervisor *Supervisor,
	preparation WorkerPreparationPort,
	authorizer RuntimeActivationAuthorizer,
) (*RuntimePortAdapter, error) {
	if supervisor == nil || preparation == nil || authorizer == nil {
		return nil, lifecycle.ErrRuntimeUnavailable
	}
	return &RuntimePortAdapter{
		supervisor:  supervisor,
		preparation: preparation,
		authorizer:  authorizer,
	}, nil
}

func (a *RuntimePortAdapter) Start(ctx context.Context, request lifecycle.RuntimeStartRequest) (lifecycle.RuntimeInstance, error) {
	if a == nil || a.supervisor == nil || a.preparation == nil || a.authorizer == nil ||
		ctx == nil || request.Validate() != nil {
		return lifecycle.RuntimeInstance{}, ErrInvalidLaunchRequest
	}
	if ready, err := a.supervisor.readyProcess(request.Identity, request.OperationID); err != nil {
		return lifecycle.RuntimeInstance{}, err
	} else if ready {
		return lifecycle.RuntimeInstance{Identity: request.Identity, Observation: domain.RuntimeObservationRunning}, nil
	}
	if err := ctx.Err(); err != nil {
		return lifecycle.RuntimeInstance{}, err
	}
	if err := a.authorizer.AuthorizeRuntimeActivation(ctx, request); err != nil {
		return lifecycle.RuntimeInstance{}, lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureStartRejected}
	}
	boundaryProvider, hasBoundaryProvider := a.preparation.(WorkerLaunchBoundaryProvider)
	if runtime.GOOS == "linux" && !hasBoundaryProvider {
		return lifecycle.RuntimeInstance{}, lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureStartRejected}
	}

	launch, listener, err := a.preparation.PrepareWorker(ctx, request)
	if err != nil {
		if listener != nil {
			_ = listener.Close()
		}
		if cleanupErr := a.releasePreparedWorker(ctx, request.Identity, request.OperationID); cleanupErr != nil ||
			errors.Is(err, ErrWorkerPreparationCleanupUncertain) {
			return lifecycle.RuntimeInstance{}, lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
		}
		return lifecycle.RuntimeInstance{}, lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureStartRejected}
	}
	if listener == nil || launch.Validate() != nil ||
		launch.OperationID != request.OperationID || launch.Identity != request.Identity {
		if listener != nil {
			_ = listener.Close()
		}
		if cleanupErr := a.releasePreparedWorker(ctx, request.Identity, request.OperationID); cleanupErr != nil {
			return lifecycle.RuntimeInstance{}, lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
		}
		return lifecycle.RuntimeInstance{}, ErrInvalidLaunchRequest
	}

	var process *Process
	if hasBoundaryProvider {
		boundary, boundaryErr := boundaryProvider.PrepareLaunchBoundary(ctx, request, launch)
		if boundaryErr != nil || boundary == nil {
			if boundary != nil {
				_ = boundary.Close()
			}
			_ = listener.Close()
			if cleanupErr := a.releasePreparedWorker(ctx, request.Identity, request.OperationID); cleanupErr != nil {
				return lifecycle.RuntimeInstance{}, lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
			}
			return lifecycle.RuntimeInstance{}, lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureStartRejected}
		}
		process, err = a.supervisor.LaunchWithBoundary(ctx, launch, boundary)
	} else {
		process, err = a.supervisor.Launch(ctx, launch)
	}
	if err != nil {
		_ = listener.Close()
		if cleanupErr := a.releasePreparedWorker(ctx, request.Identity, request.OperationID); cleanupErr != nil {
			return lifecycle.RuntimeInstance{}, lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
		}
		return lifecycle.RuntimeInstance{}, lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureStartRejected}
	}
	if committer, ok := a.preparation.(WorkerLaunchCommitter); ok {
		if err := committer.CommitWorkerLaunch(ctx, request.Identity, request.OperationID); err != nil {
			_ = listener.Close()
			return lifecycle.RuntimeInstance{}, lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
		}
	}
	if err := a.supervisor.Authenticate(ctx, request.OperationID, request.Identity, listener); err != nil {
		// Keep the process and boundary owned. Even if the worker has exited,
		// Host cleanup must inspect fresh containment evidence before Forget.
		return lifecycle.RuntimeInstance{}, classifyRuntimeError(err, lifecycle.RuntimeFailureHandshakeRejected)
	}
	select {
	case <-process.Done():
		return lifecycle.RuntimeInstance{}, lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
	default:
	}
	return lifecycle.RuntimeInstance{Identity: request.Identity, Observation: domain.RuntimeObservationRunning}, nil
}

func (a *RuntimePortAdapter) releasePreparedWorker(ctx context.Context, identity lifecycle.RuntimeIdentity, operationID string) error {
	if a == nil || a.preparation == nil || ctx == nil || operationID == "" {
		return ErrInvalidLaunchRequest
	}
	cleanupContext := context.WithoutCancel(ctx)
	if scoped, ok := a.preparation.(OperationScopedWorkerReleaser); ok {
		return scoped.ReleaseWorkerForOperation(cleanupContext, identity, operationID)
	}
	return a.preparation.ReleaseWorker(cleanupContext, identity)
}

func (a *RuntimePortAdapter) Stop(ctx context.Context, request lifecycle.RuntimeStopRequest) (domain.RuntimeObservation, error) {
	if a == nil || a.supervisor == nil || a.preparation == nil || request.Validate() != nil {
		return domain.RuntimeObservationUnknown, ErrInvalidLaunchRequest
	}
	if err := a.supervisor.GracefulShutdown(ctx, request); err != nil {
		return domain.RuntimeObservationUnknown, err
	}
	// Keep the supervisor record and boundary handle until the Host cleanup
	// coordinator verifies process absence and containment emptiness, then
	// explicitly releases them. Workspace removal is a separate Host cleanup step.
	return domain.RuntimeObservationStopped, nil
}

func (a *RuntimePortAdapter) Terminate(ctx context.Context, request lifecycle.RuntimeTerminateRequest) (domain.RuntimeObservation, error) {
	if a == nil || a.supervisor == nil || a.preparation == nil || request.Validate() != nil {
		return domain.RuntimeObservationUnknown, ErrInvalidLaunchRequest
	}
	if err := a.supervisor.Terminate(ctx, request.Identity); err != nil {
		return domain.RuntimeObservationUnknown, classifyRuntimeError(err, lifecycle.RuntimeFailureTerminationFailed)
	}
	// The Host cleanup coordinator owns boundary release after fresh containment
	// evidence. Do not close the boundary or remove the prepared workspace here.
	return domain.RuntimeObservationStopped, nil
}

func (a *RuntimePortAdapter) Observe(ctx context.Context, request lifecycle.RuntimeObserveRequest) (domain.RuntimeObservation, error) {
	if a == nil || a.supervisor == nil || request.Validate() != nil {
		return domain.RuntimeObservationUnknown, ErrInvalidLaunchRequest
	}
	if err := ctx.Err(); err != nil {
		return domain.RuntimeObservationUnknown, err
	}
	return a.supervisor.observe(request.Identity), nil
}

func (s *Supervisor) readyProcess(identity lifecycle.RuntimeIdentity, operationID string) (bool, error) {
	if s == nil || identity.Validate() != nil || operationID == "" {
		return false, ErrInvalidLaunchRequest
	}
	s.mu.Lock()
	record, exists := s.processes[identity]
	s.mu.Unlock()
	if !exists {
		return false, nil
	}
	if record.operationID != operationID || record.process == nil {
		return false, lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureIdentityMismatch}
	}
	select {
	case <-record.process.Done():
		return false, lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
	default:
	}
	record.process.mu.RLock()
	ready := record.process.ready
	record.process.mu.RUnlock()
	if !ready {
		return false, lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
	}
	return true, nil
}

func (s *Supervisor) observe(identity lifecycle.RuntimeIdentity) domain.RuntimeObservation {
	if s == nil || identity.Validate() != nil {
		return domain.RuntimeObservationUnknown
	}
	s.mu.Lock()
	record, exists := s.processes[identity]
	s.mu.Unlock()
	if !exists || record.process == nil {
		// Absence from this in-memory supervisor is not proof that an OS
		// process has exited, particularly after a host restart.
		return domain.RuntimeObservationUnknown
	}
	select {
	case <-record.process.Done():
		return domain.RuntimeObservationStopped
	default:
	}
	record.process.mu.RLock()
	ready := record.process.ready
	record.process.mu.RUnlock()
	if ready {
		return domain.RuntimeObservationRunning
	}
	return domain.RuntimeObservationUnknown
}

func classifyRuntimeError(err error, fallback lifecycle.RuntimeFailureCode) error {
	if err == nil {
		return nil
	}
	var failure lifecycle.RuntimeFailure
	if errors.As(err, &failure) && failure.Valid() {
		return failure
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
	}
	if fallback == "" {
		return fmt.Errorf("%w", err)
	}
	return lifecycle.RuntimeFailure{Code: fallback}
}
