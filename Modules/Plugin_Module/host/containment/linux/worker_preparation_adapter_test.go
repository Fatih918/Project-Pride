//go:build linux

package linux

import (
	"context"
	"errors"
	"testing"

	"pride-plugin-module/lifecycle"
	"pride-plugin-module/runtimeprocess"
)

type testWorkerPreparation struct {
	prepareErr   error
	releaseErr   error
	prepareCalls int
	releaseCalls int
}

func (p *testWorkerPreparation) PrepareWorker(context.Context, lifecycle.RuntimeStartRequest) (runtimeprocess.LaunchRequest, runtimeprocess.IPCListener, error) {
	p.prepareCalls++
	return runtimeprocess.LaunchRequest{}, nil, p.prepareErr
}

func (p *testWorkerPreparation) ReleaseWorker(context.Context, lifecycle.RuntimeIdentity) error {
	p.releaseCalls++
	return p.releaseErr
}

type testBootstrapCgroupResolver struct {
	path    string
	err     error
	calls   int
	request lifecycle.RuntimeStartRequest
}

func (r *testBootstrapCgroupResolver) ResolveBootstrapCgroupPath(_ context.Context, request lifecycle.RuntimeStartRequest) (string, error) {
	r.calls++
	r.request = request
	return r.path, r.err
}

func TestNewLinuxWorkerPreparationAdapterRequiresDependencies(t *testing.T) {
	resolver := &testBootstrapCgroupResolver{}
	if _, err := NewLinuxWorkerPreparationAdapter(nil, resolver); !errors.Is(err, ErrLinuxLaunchBoundaryResolution) {
		t.Fatalf("nil delegate error = %v", err)
	}
	if _, err := NewLinuxWorkerPreparationAdapter(&testWorkerPreparation{}, nil); !errors.Is(err, ErrLinuxLaunchBoundaryResolution) {
		t.Fatalf("nil resolver error = %v", err)
	}
}

func TestLinuxWorkerPreparationAdapterDelegatesWorkerPreparationAndRelease(t *testing.T) {
	delegate := &testWorkerPreparation{}
	adapter, err := NewLinuxWorkerPreparationAdapter(delegate, &testBootstrapCgroupResolver{})
	if err != nil {
		t.Fatal(err)
	}
	_, _, prepareErr := adapter.PrepareWorker(context.Background(), validLinuxStartRequest())
	if prepareErr != nil {
		t.Fatalf("PrepareWorker() error = %v", prepareErr)
	}
	if err := adapter.ReleaseWorker(context.Background(), validLinuxStartRequest().Identity); err != nil {
		t.Fatalf("ReleaseWorker() error = %v", err)
	}
	if delegate.prepareCalls != 1 || delegate.releaseCalls != 1 {
		t.Fatalf("delegate calls = prepare:%d release:%d, want 1 each", delegate.prepareCalls, delegate.releaseCalls)
	}
}

func TestLinuxWorkerPreparationAdapterFailsClosedWhenResolvedPathIsNotCgroupV2(t *testing.T) {
	delegate := &testWorkerPreparation{}
	resolver := &testBootstrapCgroupResolver{path: t.TempDir()}
	adapter, err := NewLinuxWorkerPreparationAdapter(delegate, resolver)
	if err != nil {
		t.Fatal(err)
	}
	request := validLinuxStartRequest()
	launch := validLinuxLaunchRequest(request)
	if _, err := adapter.PrepareLaunchBoundary(context.Background(), request, launch); !errors.Is(err, ErrLinuxLaunchBoundaryResolution) {
		t.Fatalf("PrepareLaunchBoundary() error = %v, want fail-closed resolution error", err)
	}
	if resolver.calls != 1 || resolver.request != request {
		t.Fatalf("resolver calls/request = %d/%+v, want one call with original request", resolver.calls, resolver.request)
	}
}

func TestLinuxWorkerPreparationAdapterRejectsMismatchedLaunchIdentityBeforeResolve(t *testing.T) {
	resolver := &testBootstrapCgroupResolver{path: "/unused"}
	adapter, err := NewLinuxWorkerPreparationAdapter(&testWorkerPreparation{}, resolver)
	if err != nil {
		t.Fatal(err)
	}
	request := validLinuxStartRequest()
	launch := validLinuxLaunchRequest(request)
	launch.Identity.InstanceID = "different-runtime"
	if _, err := adapter.PrepareLaunchBoundary(context.Background(), request, launch); !errors.Is(err, ErrLinuxLaunchBoundaryResolution) {
		t.Fatalf("PrepareLaunchBoundary() error = %v, want identity mismatch rejection", err)
	}
	if resolver.calls != 0 {
		t.Fatalf("resolver calls = %d, want 0 for mismatched identity", resolver.calls)
	}
}

func validLinuxStartRequest() lifecycle.RuntimeStartRequest {
	return lifecycle.RuntimeStartRequest{
		OperationID: "linux-launch-operation",
		Identity: lifecycle.RuntimeIdentity{
			InstanceID: "linux-runtime-instance",
			Artifact: lifecycle.RuntimeArtifact{
				PluginID: "example/plugin", PluginVersion: "1.0.0",
				SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
		},
		ConfigurationRef:    "config-ref",
		IsolationProfileRef: "isolation-profile",
	}
}

func validLinuxLaunchRequest(request lifecycle.RuntimeStartRequest) runtimeprocess.LaunchRequest {
	return runtimeprocess.LaunchRequest{
		OperationID:      request.OperationID,
		Identity:         request.Identity,
		ExecutablePath:   "/usr/bin/true",
		ExecutableSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		WorkingDirectory: "/tmp",
		IPCEndpoint:      "/tmp/worker.sock",
	}
}
