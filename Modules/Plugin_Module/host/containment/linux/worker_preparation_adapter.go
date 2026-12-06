//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"pride-plugin-module/lifecycle"
	"pride-plugin-module/runtimeprocess"
)

var ErrLinuxLaunchBoundaryResolution = errors.New("Linux Bootstrap cgroup launch boundary could not be resolved")

// BootstrapCgroupPathResolver resolves the absolute cgroupfs directory for a
// runtime from trusted Host-owned state. It must distinguish systemd-service
// and desktop layouts and must never consume paths from Plugin input.
type BootstrapCgroupPathResolver interface {
	ResolveBootstrapCgroupPath(context.Context, lifecycle.RuntimeStartRequest) (string, error)
}

// LinuxWorkerPreparationAdapter decorates the Host's ordinary worker
// preparation port with a mandatory Linux cgroup v2 launch-boundary provider.
type linuxRuntimeOperationKey struct {
	identity    lifecycle.RuntimeIdentity
	operationID string
}

type LinuxWorkerPreparationAdapter struct {
	delegate    runtimeprocess.WorkerPreparationPort
	resolver    BootstrapCgroupPathResolver
	provisioner *CgroupBindingProvisioner
	policy      *SystemdRuntimeProvisioningPolicy
	mu          sync.Mutex
	prepared    map[linuxRuntimeOperationKey]struct{}
}

// SystemdRuntimeProvisioningPolicy is trusted Host composition data. None of
// these fields may be sourced from Plugin manifests or RuntimeStartRequest.
type SystemdRuntimeProvisioningPolicy struct {
	HostSessionID  string
	ManagerUnit    string
	ResourceLimits CgroupResourceLimits
}

func (p SystemdRuntimeProvisioningPolicy) Validate() error {
	if strings.TrimSpace(p.HostSessionID) == "" || len(p.HostSessionID) > 128 ||
		!validSystemdServiceName(p.ManagerUnit) || p.ResourceLimits.Validate() != nil {
		return ErrCgroupProvisioningInvalid
	}
	return nil
}

// NewSystemdLinuxWorkerPreparationAdapter creates the fully integrated
// systemd-service preparation path. It provisions and durably binds the
// generation before preparing a worker; the resolver then independently
// revalidates that binding before opening the Bootstrap launch boundary.
func NewSystemdLinuxWorkerPreparationAdapter(
	delegate runtimeprocess.WorkerPreparationPort,
	resolver BootstrapCgroupPathResolver,
	provisioner *CgroupBindingProvisioner,
	policy SystemdRuntimeProvisioningPolicy,
) (*LinuxWorkerPreparationAdapter, error) {
	if delegate == nil || resolver == nil || provisioner == nil || policy.Validate() != nil {
		return nil, ErrLinuxLaunchBoundaryResolution
	}
	policy.ResourceLimits.IODevices = append([]CgroupIODeviceLimit(nil), policy.ResourceLimits.IODevices...)
	return &LinuxWorkerPreparationAdapter{
		delegate: delegate, resolver: resolver, provisioner: provisioner, policy: &policy,
		prepared: make(map[linuxRuntimeOperationKey]struct{}),
	}, nil
}

func NewLinuxWorkerPreparationAdapter(
	delegate runtimeprocess.WorkerPreparationPort,
	resolver BootstrapCgroupPathResolver,
) (*LinuxWorkerPreparationAdapter, error) {
	if delegate == nil || resolver == nil {
		return nil, ErrLinuxLaunchBoundaryResolution
	}
	return &LinuxWorkerPreparationAdapter{
		delegate: delegate, resolver: resolver,
		prepared: make(map[linuxRuntimeOperationKey]struct{}),
	}, nil
}

func (a *LinuxWorkerPreparationAdapter) PrepareWorker(
	ctx context.Context,
	request lifecycle.RuntimeStartRequest,
) (runtimeprocess.LaunchRequest, runtimeprocess.IPCListener, error) {
	if a == nil || a.delegate == nil || ctx == nil || request.Validate() != nil {
		return runtimeprocess.LaunchRequest{}, nil, ErrLinuxLaunchBoundaryResolution
	}
	if a.provisioner != nil {
		if a.policy == nil || a.policy.Validate() != nil {
			return runtimeprocess.LaunchRequest{}, nil, ErrCgroupProvisioningInvalid
		}
		_, err := a.provisioner.ProvisionAndBind(ctx, CgroupProvisionRequest{
			Identity: request.Identity, OperationID: request.OperationID,
			HostSessionID: a.policy.HostSessionID, DeploymentMode: DeploymentSystemdService,
			ManagerUnit: a.policy.ManagerUnit, ResourceLimits: a.policy.ResourceLimits,
		})
		if err != nil {
			wrapped := fmt.Errorf("provision runtime containment before worker preparation: %w", err)
			if errors.Is(err, ErrCgroupProvisioningRollback) {
				wrapped = errors.Join(wrapped, runtimeprocess.ErrWorkerPreparationCleanupUncertain)
			}
			return runtimeprocess.LaunchRequest{}, nil, wrapped
		}
	}
	launch, listener, err := a.delegate.PrepareWorker(ctx, request)
	if err != nil {
		if listener != nil {
			_ = listener.Close()
		}
		releaseErr := a.delegate.ReleaseWorker(context.WithoutCancel(ctx), request.Identity)
		var abortErr error
		if a.provisioner != nil {
			abortErr = a.provisioner.AbortStartAttempt(
				context.WithoutCancel(ctx), request.Identity, request.OperationID, a.policy.HostSessionID,
			)
		}
		if releaseErr != nil {
			return runtimeprocess.LaunchRequest{}, nil, errors.Join(
				err, releaseErr, runtimeprocess.ErrWorkerPreparationCleanupUncertain,
			)
		}
		if abortErr != nil {
			return runtimeprocess.LaunchRequest{}, nil, errors.Join(err, abortErr)
		}
		return runtimeprocess.LaunchRequest{}, nil, err
	}
	key := linuxRuntimeOperationKey{identity: request.Identity, operationID: request.OperationID}
	a.mu.Lock()
	a.prepared[key] = struct{}{}
	a.mu.Unlock()
	return launch, listener, nil
}

func (a *LinuxWorkerPreparationAdapter) ReleaseWorker(
	ctx context.Context,
	identity lifecycle.RuntimeIdentity,
) error {
	if a == nil || a.delegate == nil || ctx == nil || identity.Validate() != nil {
		return ErrLinuxLaunchBoundaryResolution
	}
	return a.delegate.ReleaseWorker(ctx, identity)
}

// ReleaseWorkerForOperation releases only preparation state created for this
// exact Runtime Start operation, then revokes/removes only its matching cgroup.
func (a *LinuxWorkerPreparationAdapter) ReleaseWorkerForOperation(
	ctx context.Context,
	identity lifecycle.RuntimeIdentity,
	operationID string,
) error {
	if a == nil || a.delegate == nil || ctx == nil || identity.Validate() != nil ||
		strings.TrimSpace(operationID) == "" || len(operationID) > 128 {
		return ErrLinuxLaunchBoundaryResolution
	}
	key := linuxRuntimeOperationKey{identity: identity, operationID: operationID}
	a.mu.Lock()
	_, prepared := a.prepared[key]
	delete(a.prepared, key)
	a.mu.Unlock()

	var releaseErr error
	if prepared {
		releaseErr = a.delegate.ReleaseWorker(ctx, identity)
	}
	if a.provisioner == nil || a.policy == nil {
		return releaseErr
	}
	abortErr := a.provisioner.AbortStartAttempt(
		context.WithoutCancel(ctx), identity, operationID, a.policy.HostSessionID,
	)
	if !prepared && errors.Is(abortErr, ErrCgroupProvisioningConflict) {
		// Another operation owns the latest binding; this failed attempt did
		// not prepare a worker or acquire authority over that generation.
		abortErr = nil
	}
	return errors.Join(releaseErr, abortErr)
}

// CommitWorkerLaunch drops preparation-only bookkeeping after Supervisor has
// taken ownership of the process and its retained containment boundary.
func (a *LinuxWorkerPreparationAdapter) CommitWorkerLaunch(
	_ context.Context,
	identity lifecycle.RuntimeIdentity,
	operationID string,
) error {
	if a == nil || identity.Validate() != nil || strings.TrimSpace(operationID) == "" {
		return ErrLinuxLaunchBoundaryResolution
	}
	key := linuxRuntimeOperationKey{identity: identity, operationID: operationID}
	a.mu.Lock()
	delete(a.prepared, key)
	a.mu.Unlock()
	return nil
}

// PrepareLaunchBoundary resolves the trusted Bootstrap cgroup and opens its
// retained directory descriptor. The supervisor will pass that descriptor to
// process creation through CLONE_INTO_CGROUP and retain it until Host cleanup.
func (a *LinuxWorkerPreparationAdapter) PrepareLaunchBoundary(
	ctx context.Context,
	request lifecycle.RuntimeStartRequest,
	launch runtimeprocess.LaunchRequest,
) (runtimeprocess.ProcessLaunchBoundary, error) {
	if a == nil || a.resolver == nil || ctx == nil ||
		request.Validate() != nil || launch.Validate() != nil ||
		launch.OperationID != request.OperationID || launch.Identity != request.Identity {
		return nil, ErrLinuxLaunchBoundaryResolution
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := a.resolver.ResolveBootstrapCgroupPath(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrLinuxLaunchBoundaryResolution, err)
	}
	boundary, err := OpenCgroupV2LaunchBoundary(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrLinuxLaunchBoundaryResolution, err)
	}
	return boundary, nil
}

var (
	_ runtimeprocess.WorkerPreparationPort         = (*LinuxWorkerPreparationAdapter)(nil)
	_ runtimeprocess.WorkerLaunchBoundaryProvider  = (*LinuxWorkerPreparationAdapter)(nil)
	_ runtimeprocess.OperationScopedWorkerReleaser = (*LinuxWorkerPreparationAdapter)(nil)
	_ runtimeprocess.WorkerLaunchCommitter         = (*LinuxWorkerPreparationAdapter)(nil)
)
