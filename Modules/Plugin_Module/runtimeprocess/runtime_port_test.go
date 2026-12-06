package runtimeprocess

import (
	"context"
	"errors"
	"runtime"
	"testing"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
)

type unusedWorkerPreparation struct{}

func (unusedWorkerPreparation) PrepareWorker(context.Context, lifecycle.RuntimeStartRequest) (LaunchRequest, IPCListener, error) {
	return LaunchRequest{}, nil, ErrInvalidLaunchRequest
}

func (unusedWorkerPreparation) ReleaseWorker(context.Context, lifecycle.RuntimeIdentity) error {
	return nil
}

type recordingWorkerPreparation struct {
	calls int
}

func (p *recordingWorkerPreparation) PrepareWorker(context.Context, lifecycle.RuntimeStartRequest) (LaunchRequest, IPCListener, error) {
	p.calls++
	return LaunchRequest{}, nil, errors.New("preparation should not be reached")
}

func (*recordingWorkerPreparation) ReleaseWorker(context.Context, lifecycle.RuntimeIdentity) error {
	return nil
}

type runtimeActivationAuthorizerFunc func(context.Context, lifecycle.RuntimeStartRequest) error

func (f runtimeActivationAuthorizerFunc) AuthorizeRuntimeActivation(ctx context.Context, request lifecycle.RuntimeStartRequest) error {
	return f(ctx, request)
}

func TestRuntimePortAdapterRequiresDependencies(t *testing.T) {
	if _, err := NewRuntimePortAdapter(nil, unusedWorkerPreparation{}); err == nil {
		t.Fatal("expected missing supervisor to be rejected")
	}
	if _, err := NewRuntimePortAdapter(NewSupervisor(), nil); err == nil {
		t.Fatal("expected missing preparation port to be rejected")
	}
	if _, err := NewRuntimePortAdapterWithAuthorizer(NewSupervisor(), unusedWorkerPreparation{}, nil); err == nil {
		t.Fatal("expected missing activation authorizer to be rejected")
	}
}

func TestRuntimePortAdapterStartFailsClosedWithoutContainmentAuthorizer(t *testing.T) {
	preparation := &recordingWorkerPreparation{}
	adapter, err := NewRuntimePortAdapter(NewSupervisor(), preparation)
	if err != nil {
		t.Fatalf("NewRuntimePortAdapter() error = %v", err)
	}

	_, err = adapter.Start(context.Background(), validStartRequest())
	var failure lifecycle.RuntimeFailure
	if !errors.As(err, &failure) || failure.Code != lifecycle.RuntimeFailureStartRejected {
		t.Fatalf("Start() error = %v, want RUNTIME_START_REJECTED", err)
	}
	if preparation.calls != 0 {
		t.Fatalf("PrepareWorker() calls = %d, want 0 before containment authorization", preparation.calls)
	}
}

func TestRuntimePortAdapterRequiresLinuxLaunchBoundaryProvider(t *testing.T) {
	preparation := &recordingWorkerPreparation{}
	authorized := false
	authorizer := runtimeActivationAuthorizerFunc(func(_ context.Context, request lifecycle.RuntimeStartRequest) error {
		want := validStartRequest()
		if request != want {
			t.Fatalf("authorizer request = %+v, want %+v", request, want)
		}
		authorized = true
		return nil
	})
	adapter, err := NewRuntimePortAdapterWithAuthorizer(NewSupervisor(), preparation, authorizer)
	if err != nil {
		t.Fatalf("NewRuntimePortAdapterWithAuthorizer() error = %v", err)
	}

	_, err = adapter.Start(context.Background(), validStartRequest())
	if err == nil {
		t.Fatal("expected worker preparation to fail after authorization")
	}
	if !authorized {
		t.Fatal("activation authorizer was not called")
	}
	if runtime.GOOS == "linux" {
		if preparation.calls != 0 {
			t.Fatalf("PrepareWorker() calls = %d, want 0 without a Host launch-boundary provider", preparation.calls)
		}
	} else if preparation.calls != 1 {
		t.Fatalf("PrepareWorker() calls = %d, want 1 after authorization", preparation.calls)
	}
}

func TestRuntimePortAdapterObserveDoesNotInferStoppedFromMissingProcess(t *testing.T) {
	adapter, err := NewRuntimePortAdapter(NewSupervisor(), unusedWorkerPreparation{})
	if err != nil {
		t.Fatalf("NewRuntimePortAdapter() error = %v", err)
	}
	identity := validStartRequest().Identity
	observation, err := adapter.Observe(context.Background(), lifecycle.RuntimeObserveRequest{Identity: identity})
	if err != nil {
		t.Fatalf("Observe() error = %v", err)
	}
	if observation != domain.RuntimeObservationUnknown {
		t.Fatalf("Observe() = %q, want UNKNOWN", observation)
	}
}

func validStartRequest() lifecycle.RuntimeStartRequest {
	return lifecycle.RuntimeStartRequest{
		OperationID: "launch-operation-001",
		Identity: lifecycle.RuntimeIdentity{
			InstanceID: "runtime-instance-001",
			Artifact: lifecycle.RuntimeArtifact{
				PluginID:      "example/plugin",
				PluginVersion: "1.0.0",
				SHA256:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
		},
		ConfigurationRef:    "config-ref-001",
		IsolationProfileRef: "isolation-profile-001",
	}
}
