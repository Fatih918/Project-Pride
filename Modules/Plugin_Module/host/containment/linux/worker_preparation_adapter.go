//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"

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
type LinuxWorkerPreparationAdapter struct {
	delegate runtimeprocess.WorkerPreparationPort
	resolver BootstrapCgroupPathResolver
}

func NewLinuxWorkerPreparationAdapter(
	delegate runtimeprocess.WorkerPreparationPort,
	resolver BootstrapCgroupPathResolver,
) (*LinuxWorkerPreparationAdapter, error) {
	if delegate == nil || resolver == nil {
		return nil, ErrLinuxLaunchBoundaryResolution
	}
	return &LinuxWorkerPreparationAdapter{delegate: delegate, resolver: resolver}, nil
}

func (a *LinuxWorkerPreparationAdapter) PrepareWorker(
	ctx context.Context,
	request lifecycle.RuntimeStartRequest,
) (runtimeprocess.LaunchRequest, runtimeprocess.IPCListener, error) {
	if a == nil || a.delegate == nil {
		return runtimeprocess.LaunchRequest{}, nil, ErrLinuxLaunchBoundaryResolution
	}
	return a.delegate.PrepareWorker(ctx, request)
}

func (a *LinuxWorkerPreparationAdapter) ReleaseWorker(
	ctx context.Context,
	identity lifecycle.RuntimeIdentity,
) error {
	if a == nil || a.delegate == nil {
		return ErrLinuxLaunchBoundaryResolution
	}
	return a.delegate.ReleaseWorker(ctx, identity)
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
	_ runtimeprocess.WorkerPreparationPort        = (*LinuxWorkerPreparationAdapter)(nil)
	_ runtimeprocess.WorkerLaunchBoundaryProvider = (*LinuxWorkerPreparationAdapter)(nil)
)
