package runtimeprocess

import (
	"context"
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

func TestRuntimePortAdapterRequiresDependencies(t *testing.T) {
	if _, err := NewRuntimePortAdapter(nil, unusedWorkerPreparation{}); err == nil {
		t.Fatal("expected missing supervisor to be rejected")
	}
	if _, err := NewRuntimePortAdapter(NewSupervisor(), nil); err == nil {
		t.Fatal("expected missing preparation port to be rejected")
	}
}

func TestRuntimePortAdapterObserveDoesNotInferStoppedFromMissingProcess(t *testing.T) {
	adapter, err := NewRuntimePortAdapter(NewSupervisor(), unusedWorkerPreparation{})
	if err != nil {
		t.Fatalf("NewRuntimePortAdapter() error = %v", err)
	}
	identity := lifecycle.RuntimeIdentity{
		InstanceID: "runtime-instance-001",
		Artifact: lifecycle.RuntimeArtifact{
			PluginID:      "example/plugin",
			PluginVersion: "1.0.0",
			SHA256:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
	}
	observation, err := adapter.Observe(context.Background(), lifecycle.RuntimeObserveRequest{Identity: identity})
	if err != nil {
		t.Fatalf("Observe() error = %v", err)
	}
	if observation != domain.RuntimeObservationUnknown {
		t.Fatalf("Observe() = %q, want UNKNOWN", observation)
	}
}
