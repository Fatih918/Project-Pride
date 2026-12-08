//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"pride-plugin-module/lifecycle"
	"pride-plugin-module/runtimeprocess"
)

var (
	ErrPayloadBrokerRuntimeNotStarted = errors.New("payload broker runtime integration is not started")
	ErrPayloadBrokerHostRuntime       = errors.New("payload broker Host runtime integration failed")
)

// PayloadBrokerHostRuntime composes the Host session publisher with the
// systemd-service worker preparation path. Start must complete before the
// Host exposes Runtime Start, Bootstrap, or Plugin discovery.
//
// Every prepared runtime is published to the broker identity snapshot before
// this method returns a launch request. A publication failure aborts the
// exact start attempt and returns no launch request.
type PayloadBrokerHostRuntime struct {
	mu          sync.RWMutex
	session     *PayloadBrokerHostSession
	delegate    runtimeprocess.WorkerPreparationPort
	resolver    BootstrapCgroupPathResolver
	provisioner *CgroupBindingProvisioner
	managerUnit string
	limits      CgroupResourceLimits
	adapter     *LinuxWorkerPreparationAdapter
	started     bool
}

func NewPayloadBrokerHostRuntime(
	publisher PayloadBrokerHostStatePublisherPort,
	delegate runtimeprocess.WorkerPreparationPort,
	resolver BootstrapCgroupPathResolver,
	provisioner *CgroupBindingProvisioner,
	managerUnit string,
	limits CgroupResourceLimits,
) (*PayloadBrokerHostRuntime, error) {
	if publisher == nil || delegate == nil || resolver == nil || provisioner == nil ||
		!validSystemdServiceName(managerUnit) || limits.Validate() != nil {
		return nil, ErrPayloadBrokerHostRuntime
	}
	session, err := NewPayloadBrokerHostSession(publisher)
	if err != nil {
		return nil, errors.Join(ErrPayloadBrokerHostRuntime, err)
	}
	limits.IODevices = append([]CgroupIODeviceLimit(nil), limits.IODevices...)
	return &PayloadBrokerHostRuntime{
		session: session, delegate: delegate, resolver: resolver,
		provisioner: provisioner, managerUnit: managerUnit, limits: limits,
	}, nil
}

// Start publishes a fresh, empty Host-session snapshot before making the
// worker-preparation adapter available to callers.
func (r *PayloadBrokerHostRuntime) Start(ctx context.Context) error {
	if r == nil || r.session == nil || ctx == nil {
		return ErrPayloadBrokerHostRuntime
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.started {
		return ErrPayloadBrokerHostRuntime
	}
	if err := r.session.Start(ctx); err != nil {
		return errors.Join(ErrPayloadBrokerHostRuntime, err)
	}
	sessionID, err := r.session.HostSessionID()
	if err != nil {
		return errors.Join(ErrPayloadBrokerHostRuntime, err)
	}
	adapter, err := NewSystemdLinuxWorkerPreparationAdapter(
		r.delegate, r.resolver, r.provisioner,
		SystemdRuntimeProvisioningPolicy{
			HostSessionID: sessionID, ManagerUnit: r.managerUnit,
			ResourceLimits: r.limits,
		},
	)
	if err != nil {
		return errors.Join(ErrPayloadBrokerHostRuntime, err)
	}
	r.adapter = adapter
	r.started = true
	return nil
}

func (r *PayloadBrokerHostRuntime) workerAdapter() (*LinuxWorkerPreparationAdapter, error) {
	if r == nil {
		return nil, ErrPayloadBrokerRuntimeNotStarted
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.started || r.adapter == nil {
		return nil, ErrPayloadBrokerRuntimeNotStarted
	}
	return r.adapter, nil
}

// PrepareWorker provisions and prepares the worker, then refreshes the broker
// identity snapshot before returning the launch request to the supervisor.
func (r *PayloadBrokerHostRuntime) PrepareWorker(
	ctx context.Context,
	request lifecycle.RuntimeStartRequest,
) (runtimeprocess.LaunchRequest, runtimeprocess.IPCListener, error) {
	adapter, err := r.workerAdapter()
	if err != nil {
		return runtimeprocess.LaunchRequest{}, nil, err
	}
	launch, listener, err := adapter.PrepareWorker(ctx, request)
	if err != nil {
		return runtimeprocess.LaunchRequest{}, nil, err
	}
	if err := r.session.PublishAfterBindingChange(ctx); err != nil {
		if listener != nil {
			_ = listener.Close()
		}
		cleanupErr := adapter.ReleaseWorkerForOperation(
			context.WithoutCancel(ctx), request.Identity, request.OperationID,
		)
		cleanupUncertain := error(nil)
		if cleanupErr != nil {
			cleanupUncertain = runtimeprocess.ErrWorkerPreparationCleanupUncertain
		}
		return runtimeprocess.LaunchRequest{}, nil, errors.Join(
			fmt.Errorf("%w: publish runtime identity snapshot before launch: %v", ErrPayloadBrokerHostRuntime, err),
			cleanupErr,
			cleanupUncertain,
		)
	}
	return launch, listener, nil
}

func (r *PayloadBrokerHostRuntime) ReleaseWorker(
	ctx context.Context,
	identity lifecycle.RuntimeIdentity,
) error {
	adapter, err := r.workerAdapter()
	if err != nil {
		return err
	}
	return adapter.ReleaseWorker(ctx, identity)
}

// ReleaseWorkerForOperation revokes/removes the exact generation and then
// refreshes the broker snapshot. Both errors are retained; callers must keep
// activation unavailable if either operation fails.
func (r *PayloadBrokerHostRuntime) ReleaseWorkerForOperation(
	ctx context.Context,
	identity lifecycle.RuntimeIdentity,
	operationID string,
) error {
	if ctx == nil {
		return ErrPayloadBrokerHostRuntime
	}
	adapter, err := r.workerAdapter()
	if err != nil {
		return err
	}
	releaseErr := adapter.ReleaseWorkerForOperation(ctx, identity, operationID)
	publishErr := r.session.PublishAfterBindingChange(context.WithoutCancel(ctx))
	return errors.Join(releaseErr, publishErr)
}

func (r *PayloadBrokerHostRuntime) CommitWorkerLaunch(
	ctx context.Context,
	identity lifecycle.RuntimeIdentity,
	operationID string,
) error {
	adapter, err := r.workerAdapter()
	if err != nil {
		return err
	}
	return adapter.CommitWorkerLaunch(ctx, identity, operationID)
}

func (r *PayloadBrokerHostRuntime) PrepareLaunchBoundary(
	ctx context.Context,
	request lifecycle.RuntimeStartRequest,
	launch runtimeprocess.LaunchRequest,
) (runtimeprocess.ProcessLaunchBoundary, error) {
	adapter, err := r.workerAdapter()
	if err != nil {
		return nil, err
	}
	return adapter.PrepareLaunchBoundary(ctx, request, launch)
}

// PublishAfterBindingChange refreshes the broker identity snapshot after
// cleanup or another Host-owned durable binding transition.
func (r *PayloadBrokerHostRuntime) PublishAfterBindingChange(ctx context.Context) error {
	if r == nil || ctx == nil {
		return ErrPayloadBrokerRuntimeNotStarted
	}
	if _, err := r.workerAdapter(); err != nil {
		return err
	}
	return r.session.PublishAfterBindingChange(ctx)
}

func (r *PayloadBrokerHostRuntime) HostSessionID() (string, error) {
	if _, err := r.workerAdapter(); err != nil {
		return "", err
	}
	return r.session.HostSessionID()
}

var (
	_ runtimeprocess.WorkerPreparationPort         = (*PayloadBrokerHostRuntime)(nil)
	_ runtimeprocess.WorkerLaunchBoundaryProvider  = (*PayloadBrokerHostRuntime)(nil)
	_ runtimeprocess.OperationScopedWorkerReleaser = (*PayloadBrokerHostRuntime)(nil)
	_ runtimeprocess.WorkerLaunchCommitter         = (*PayloadBrokerHostRuntime)(nil)
)
