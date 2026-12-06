//go:build linux

package linux

import (
	"context"
	"errors"
	"testing"
	"time"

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
	request := validLinuxStartRequest()
	if err := adapter.ReleaseWorkerForOperation(context.Background(), request.Identity, request.OperationID); err != nil {
		t.Fatalf("ReleaseWorkerForOperation() error = %v", err)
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

type provisioningOrderWorker struct {
	store        *provisionerTestStore
	calls        int
	releaseCalls int
	err          error
}

func (w *provisioningOrderWorker) PrepareWorker(context.Context, lifecycle.RuntimeStartRequest) (runtimeprocess.LaunchRequest, runtimeprocess.IPCListener, error) {
	w.calls++
	if !w.store.has || w.store.latest.State != CgroupBindingReady {
		return runtimeprocess.LaunchRequest{}, nil, errors.New("worker preparation ran before READY cgroup binding")
	}
	return runtimeprocess.LaunchRequest{}, nil, w.err
}
func (w *provisioningOrderWorker) ReleaseWorker(context.Context, lifecycle.RuntimeIdentity) error {
	w.releaseCalls++
	return nil
}

func validSystemdProvisioningPolicy() SystemdRuntimeProvisioningPolicy {
	return SystemdRuntimeProvisioningPolicy{
		HostSessionID: "host-session-1",
		ManagerUnit:   "pride-host.service",
		ResourceLimits: CgroupResourceLimits{
			CPUQuotaMicros: 50000, CPUPeriodMicros: 100000,
			MemoryMaxBytes: 536870912, PIDsMax: 128,
			IODevices: []CgroupIODeviceLimit{{Major: 8, Minor: 0, RBPS: 10485760, WBPS: 10485760}},
		},
	}
}

func TestSystemdLinuxWorkerPreparationProvisionsBeforeDelegating(t *testing.T) {
	store := &provisionerTestStore{}
	manager := &provisionerTestManager{result: ProvisionedCgroup{
		RelativePath: "system.slice/pride-host.service/runtime-abcd/bootstrap",
		ManagerUnit:  "pride-host.service",
	}}
	provisioner, err := NewCgroupBindingProvisioner(store, manager)
	if err != nil {
		t.Fatal(err)
	}
	delegate := &provisioningOrderWorker{store: store}
	adapter, err := NewSystemdLinuxWorkerPreparationAdapter(
		delegate, &testBootstrapCgroupResolver{}, provisioner, validSystemdProvisioningPolicy(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := adapter.PrepareWorker(context.Background(), validLinuxStartRequest()); err != nil {
		t.Fatal(err)
	}
	if delegate.calls != 1 || !store.has || store.latest.State != CgroupBindingReady {
		t.Fatalf("delegate calls=%d binding=%+v", delegate.calls, store.latest)
	}
	if len(manager.calls) != 2 || manager.calls[0] != "provision" || manager.calls[1] != "verify" {
		t.Fatalf("manager calls = %v, want provision then verify", manager.calls)
	}
}

func TestSystemdLinuxWorkerPreparationAbortsBindingWhenDelegateFails(t *testing.T) {
	store := &provisionerTestStore{}
	manager := &provisionerTestManager{result: ProvisionedCgroup{
		RelativePath: "system.slice/pride-host.service/runtime-abcd/bootstrap",
		ManagerUnit:  "pride-host.service",
	}}
	provisioner, _ := NewCgroupBindingProvisioner(store, manager)
	delegate := &provisioningOrderWorker{store: store, err: errors.New("worker preparation failed")}
	adapter, err := NewSystemdLinuxWorkerPreparationAdapter(
		delegate, &testBootstrapCgroupResolver{}, provisioner, validSystemdProvisioningPolicy(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := adapter.PrepareWorker(context.Background(), validLinuxStartRequest()); err == nil {
		t.Fatal("expected delegated worker preparation failure")
	}
	if store.latest.State != CgroupBindingRevoked {
		t.Fatalf("binding state = %s, want REVOKED", store.latest.State)
	}
	if len(manager.calls) != 3 || manager.calls[2] != "remove" {
		t.Fatalf("manager calls = %v, want provisioning, verification, rollback", manager.calls)
	}
}

func TestSystemdLinuxWorkerPreparationRejectsInvalidTrustedPolicy(t *testing.T) {
	provisioner, _ := NewCgroupBindingProvisioner(&provisionerTestStore{}, &provisionerTestManager{})
	policy := validSystemdProvisioningPolicy()
	policy.HostSessionID = ""
	if _, err := NewSystemdLinuxWorkerPreparationAdapter(
		&testWorkerPreparation{}, &testBootstrapCgroupResolver{}, provisioner, policy,
	); !errors.Is(err, ErrLinuxLaunchBoundaryResolution) {
		t.Fatalf("constructor error = %v, want fail-closed rejection", err)
	}
}

func TestSystemdRuntimeStartProvisioningPublishesBindingConsumedByLaunchResolver(t *testing.T) {
	store := newTestBindingStore(t)
	request := validTestStartRequest()
	policy := validSystemdProvisioningPolicy()
	policy.HostSessionID = "host-session-01"
	provisionRequest := CgroupProvisionRequest{
		Identity: request.Identity, OperationID: request.OperationID,
		HostSessionID: policy.HostSessionID, Generation: 1,
		DeploymentMode: DeploymentSystemdService, ManagerUnit: policy.ManagerUnit,
		ResourceLimits: policy.ResourceLimits,
	}
	manager := &provisionerTestManager{result: ProvisionedCgroup{
		RelativePath: "system.slice/pride-host.service/" + runtimeCgroupName(provisionRequest) + "/bootstrap",
		ManagerUnit:  policy.ManagerUnit,
	}}
	provisioner, err := NewCgroupBindingProvisioner(store, manager)
	if err != nil {
		t.Fatal(err)
	}
	reader := &bindingTestSystemdReader{snapshot: SystemdUnitSnapshot{
		Name: policy.ManagerUnit, ControlGroup: "/system.slice/pride-host.service",
		ActiveState: "active", Delegate: true,
		DelegateControllers: []string{"cpu", "memory", "pids", "io"},
	}}
	resolver, err := NewSQLiteBootstrapCgroupPathResolver(
		store, DeploymentSystemdService, "/sys/fs/cgroup", policy.HostSessionID, reader, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	delegate := &testWorkerPreparation{}
	adapter, err := NewSystemdLinuxWorkerPreparationAdapter(delegate, resolver, provisioner, policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := adapter.PrepareWorker(context.Background(), request); err != nil {
		t.Fatalf("PrepareWorker() error = %v", err)
	}
	resolved, err := resolver.ResolveBootstrapCgroupPath(context.Background(), request)
	if err != nil {
		t.Fatalf("resolve newly published binding: %v", err)
	}
	want := "/sys/fs/cgroup/system.slice/pride-host.service/" + runtimeCgroupName(provisionRequest) + "/bootstrap"
	if resolved != want {
		t.Fatalf("resolved Bootstrap cgroup = %q, want %q", resolved, want)
	}
	if reader.calls != 1 {
		t.Fatalf("systemd manager reads = %d, want 1", reader.calls)
	}
}

func TestSystemdLinuxWorkerPreparationMarksRollbackFailureAsUncertain(t *testing.T) {
	store := &provisionerTestStore{}
	manager := &provisionerTestManager{
		result: ProvisionedCgroup{
			RelativePath: "system.slice/pride-host.service/runtime-abcd/bootstrap",
			ManagerUnit:  "pride-host.service",
		},
		verifyErr: errors.New("kernel read-back failed"),
		removeErr: errors.New("rollback could not remove partial cgroup"),
	}
	provisioner, _ := NewCgroupBindingProvisioner(store, manager)
	adapter, err := NewSystemdLinuxWorkerPreparationAdapter(
		&testWorkerPreparation{}, &testBootstrapCgroupResolver{}, provisioner, validSystemdProvisioningPolicy(),
	)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = adapter.PrepareWorker(context.Background(), validLinuxStartRequest())
	if !errors.Is(err, ErrCgroupProvisioningRollback) ||
		!errors.Is(err, runtimeprocess.ErrWorkerPreparationCleanupUncertain) {
		t.Fatalf("PrepareWorker() error = %v, want uncertain rollback classification", err)
	}
	if store.has {
		t.Fatal("failed provisioning rollback must not publish a READY binding")
	}
}

func TestSystemdLinuxWorkerPreparationDoesNotReleaseAnotherOperationsWorkspace(t *testing.T) {
	request := validLinuxStartRequest()
	previous := CgroupBinding{
		Identity: request.Identity, OperationID: "previous-operation", HostSessionID: "host-session-1",
		Generation: 1, Revision: 1, DeploymentMode: DeploymentSystemdService,
		ManagerUnit:  "pride-host.service",
		RelativePath: "system.slice/pride-host.service/runtime-old/bootstrap",
		State:        CgroupBindingReady, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	store := &provisionerTestStore{latest: previous, has: true}
	manager := &provisionerTestManager{}
	provisioner, _ := NewCgroupBindingProvisioner(store, manager)
	delegate := &provisioningOrderWorker{store: store}
	adapter, err := NewSystemdLinuxWorkerPreparationAdapter(
		delegate, &testBootstrapCgroupResolver{}, provisioner, validSystemdProvisioningPolicy(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := adapter.ReleaseWorkerForOperation(context.Background(), request.Identity, request.OperationID); err != nil {
		t.Fatal(err)
	}
	if delegate.releaseCalls != 0 || store.latest.OperationID != "previous-operation" ||
		store.latest.State != CgroupBindingReady || len(manager.calls) != 0 {
		t.Fatalf("another operation was touched: release calls=%d binding=%+v manager=%v",
			delegate.releaseCalls, store.latest, manager.calls)
	}
}

func TestLinuxWorkerPreparationCommitClearsPreparationOwnership(t *testing.T) {
	request := validLinuxStartRequest()
	delegate := &provisioningOrderWorker{store: &provisionerTestStore{
		has: true, latest: CgroupBinding{State: CgroupBindingReady},
	}}
	adapter, err := NewLinuxWorkerPreparationAdapter(delegate, &testBootstrapCgroupResolver{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := adapter.PrepareWorker(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if err := adapter.CommitWorkerLaunch(context.Background(), request.Identity, request.OperationID); err != nil {
		t.Fatal(err)
	}
	if err := adapter.ReleaseWorkerForOperation(context.Background(), request.Identity, request.OperationID); err != nil {
		t.Fatal(err)
	}
	if delegate.releaseCalls != 0 {
		t.Fatalf("delegate ReleaseWorker calls = %d after committed launch, want 0", delegate.releaseCalls)
	}
}
