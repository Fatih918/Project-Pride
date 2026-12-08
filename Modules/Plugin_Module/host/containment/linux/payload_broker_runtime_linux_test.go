//go:build linux

package linux

import (
	"context"
	"errors"
	"testing"

	"pride-plugin-module/lifecycle"
	"pride-plugin-module/runtimeprocess"
)

type runtimeIntegrationPublisher struct {
	calls       int
	failOnCall  int
	sessionIDs  []string
	published   []int
}

func (p *runtimeIntegrationPublisher) Publish(_ context.Context, sessionID string) (PayloadBrokerHostStatePublication, error) {
	p.calls++
	p.sessionIDs = append(p.sessionIDs, sessionID)
	count := 0
	if p.calls > 1 {
		count = 1
	}
	p.published = append(p.published, count)
	if p.failOnCall == p.calls {
		return PayloadBrokerHostStatePublication{}, errors.New("injected publication failure")
	}
	return PayloadBrokerHostStatePublication{HostSessionID: sessionID, PublishedRuntime: count}, nil
}

func newPayloadBrokerHostRuntimeForTest(t *testing.T, publisher *runtimeIntegrationPublisher, delegate runtimeprocess.WorkerPreparationPort) (*PayloadBrokerHostRuntime, *provisionerTestStore, *provisionerTestManager) {
	t.Helper()
	store := &provisionerTestStore{}
	manager := &provisionerTestManager{result: ProvisionedCgroup{
		RelativePath: "system.slice/pride-host.service/runtime-abcd/bootstrap",
		ManagerUnit:  "pride-host.service",
	}}
	provisioner, err := NewCgroupBindingProvisioner(store, manager)
	if err != nil {
		t.Fatal(err)
	}
	policy := validSystemdProvisioningPolicy()
	runtime, err := NewPayloadBrokerHostRuntime(
		publisher, delegate, &testBootstrapCgroupResolver{}, provisioner,
		policy.ManagerUnit, policy.ResourceLimits,
	)
	if err != nil {
		t.Fatal(err)
	}
	return runtime, store, manager
}

func TestPayloadBrokerHostRuntimeRejectsRuntimeWorkBeforeStart(t *testing.T) {
	publisher := &runtimeIntegrationPublisher{}
	delegate := &testWorkerPreparation{}
	runtime, _, _ := newPayloadBrokerHostRuntimeForTest(t, publisher, delegate)
	request := validLinuxStartRequest()

	if _, _, err := runtime.PrepareWorker(context.Background(), request); !errors.Is(err, ErrPayloadBrokerRuntimeNotStarted) {
		t.Fatalf("PrepareWorker() error = %v, want not-started rejection", err)
	}
	if delegate.prepareCalls != 0 || publisher.calls != 0 {
		t.Fatalf("delegate/publisher calls = %d/%d, want 0/0", delegate.prepareCalls, publisher.calls)
	}
}

func TestPayloadBrokerHostRuntimePublishesSessionBeforePreparingRuntime(t *testing.T) {
	publisher := &runtimeIntegrationPublisher{}
	delegate := &testWorkerPreparation{}
	runtime, store, _ := newPayloadBrokerHostRuntimeForTest(t, publisher, delegate)

	if err := runtime.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	sessionID, err := runtime.HostSessionID()
	if err != nil {
		t.Fatal(err)
	}
	if sessionID == "" || publisher.calls != 1 || publisher.published[0] != 0 {
		t.Fatalf("initial session publication = id:%q calls:%d published:%v", sessionID, publisher.calls, publisher.published)
	}

	if _, _, err := runtime.PrepareWorker(context.Background(), validLinuxStartRequest()); err != nil {
		t.Fatal(err)
	}
	if publisher.calls != 2 || publisher.sessionIDs[1] != sessionID {
		t.Fatalf("post-provision publication = calls:%d sessions:%v, want same session", publisher.calls, publisher.sessionIDs)
	}
	if !store.has || store.latest.HostSessionID != sessionID || store.latest.State != CgroupBindingReady {
		t.Fatalf("durable binding = %+v, want READY binding in active Host session %q", store.latest, sessionID)
	}
	if delegate.prepareCalls != 1 {
		t.Fatalf("delegate PrepareWorker calls = %d, want 1", delegate.prepareCalls)
	}
}

func TestPayloadBrokerHostRuntimeDoesNotReturnLaunchWhenPublicationFails(t *testing.T) {
	publisher := &runtimeIntegrationPublisher{failOnCall: 2}
	delegate := &testWorkerPreparation{}
	runtime, store, manager := newPayloadBrokerHostRuntimeForTest(t, publisher, delegate)
	if err := runtime.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	launch, listener, err := runtime.PrepareWorker(context.Background(), validLinuxStartRequest())
	if !errors.Is(err, ErrPayloadBrokerHostRuntime) {
		t.Fatalf("PrepareWorker() error = %v, want publication failure", err)
	}
	if launch != (runtimeprocess.LaunchRequest{}) || listener != nil {
		t.Fatalf("launch/listener escaped after publication failure: %+v / %v", launch, listener)
	}
	if !store.has || store.latest.State != CgroupBindingRevoked {
		t.Fatalf("binding after failed publication = %+v, want REVOKED", store.latest)
	}
	if delegate.releaseCalls != 1 || len(manager.calls) < 3 || manager.calls[len(manager.calls)-1] != "remove" {
		t.Fatalf("cleanup calls release:%d manager:%v, want exact start rollback", delegate.releaseCalls, manager.calls)
	}
}

func TestPayloadBrokerHostRuntimeRefreshesSnapshotAfterOperationRelease(t *testing.T) {
	publisher := &runtimeIntegrationPublisher{}
	delegate := &testWorkerPreparation{}
	runtime, store, _ := newPayloadBrokerHostRuntimeForTest(t, publisher, delegate)
	if err := runtime.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	request := validLinuxStartRequest()
	if _, _, err := runtime.PrepareWorker(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if err := runtime.ReleaseWorkerForOperation(context.Background(), request.Identity, request.OperationID); err != nil {
		t.Fatal(err)
	}
	if publisher.calls != 3 || publisher.sessionIDs[0] != publisher.sessionIDs[2] {
		t.Fatalf("publication calls/sessions = %d/%v, want initial, READY and release snapshots in same session", publisher.calls, publisher.sessionIDs)
	}
	if !store.has || store.latest.State != CgroupBindingRevoked || !store.latest.Removed {
		t.Fatalf("binding after operation release = %+v, want revoked and removed", store.latest)
	}
}

func TestPayloadBrokerHostRuntimeRejectsRepeatedStart(t *testing.T) {
	runtime, _, _ := newPayloadBrokerHostRuntimeForTest(t, &runtimeIntegrationPublisher{}, &testWorkerPreparation{})
	if err := runtime.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Start(context.Background()); !errors.Is(err, ErrPayloadBrokerHostRuntime) {
		t.Fatalf("second Start() error = %v, want repeated-start rejection", err)
	}
}

var _ lifecycle.RuntimeIdentity
