package startup

import (
	"context"
	"errors"
	"testing"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
)

type runtimeReconciliationRepositoryStub struct {
	identities []lifecycle.RuntimeIdentity
	observed   []domain.RuntimeObservation
	persisted  []lifecycle.RuntimeIdentity
	listErr    error
	persistErr error
}

func (s *runtimeReconciliationRepositoryStub) ListRuntimeIdentities(context.Context) ([]lifecycle.RuntimeIdentity, error) {
	return append([]lifecycle.RuntimeIdentity(nil), s.identities...), s.listErr
}

func (s *runtimeReconciliationRepositoryStub) ReconcileRuntimeObservation(_ context.Context, identity lifecycle.RuntimeIdentity, observation domain.RuntimeObservation) error {
	s.persisted = append(s.persisted, identity)
	s.observed = append(s.observed, observation)
	return s.persistErr
}

type runtimeReconciliationPortStub struct {
	observation domain.RuntimeObservation
	err         error
	calls       []lifecycle.RuntimeIdentity
}

func (s *runtimeReconciliationPortStub) Start(context.Context, lifecycle.RuntimeStartRequest) (lifecycle.RuntimeInstance, error) {
	panic("startup reconciliation must never start a Plugin")
}
func (s *runtimeReconciliationPortStub) Stop(context.Context, lifecycle.RuntimeStopRequest) (domain.RuntimeObservation, error) {
	panic("startup reconciliation must never stop a Plugin")
}
func (s *runtimeReconciliationPortStub) Terminate(context.Context, lifecycle.RuntimeTerminateRequest) (domain.RuntimeObservation, error) {
	panic("startup reconciliation must never terminate a Plugin")
}
func (s *runtimeReconciliationPortStub) Observe(_ context.Context, request lifecycle.RuntimeObserveRequest) (domain.RuntimeObservation, error) {
	s.calls = append(s.calls, request.Identity)
	return s.observation, s.err
}

func reconciliationIdentity() lifecycle.RuntimeIdentity {
	return lifecycle.RuntimeIdentity{
		InstanceID: "host-instance-1",
		Artifact: lifecycle.RuntimeArtifact{
			PluginID: "example.plugin", PluginVersion: "1.2.3",
			SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		},
	}
}

func TestRuntimeStateReconcilerPersistsConfirmedObservations(t *testing.T) {
	for _, observation := range []domain.RuntimeObservation{domain.RuntimeObservationRunning, domain.RuntimeObservationStopped} {
		t.Run(runtimeObservationName(observation), func(t *testing.T) {
			repository := &runtimeReconciliationRepositoryStub{identities: []lifecycle.RuntimeIdentity{reconciliationIdentity()}}
			runtime := &runtimeReconciliationPortStub{observation: observation}
			reconciler, err := NewRuntimeStateReconciler(repository, runtime)
			if err != nil {
				t.Fatal(err)
			}
			if err := reconciler.Reconcile(context.Background()); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			if len(runtime.calls) != 1 || runtime.calls[0] != reconciliationIdentity() {
				t.Fatalf("Observe calls = %#v", runtime.calls)
			}
			if len(repository.observed) != 1 || repository.observed[0] != observation {
				t.Fatalf("persisted observations = %#v", repository.observed)
			}
		})
	}
}

func TestRuntimeStateReconcilerFailsClosedForAmbiguousObservation(t *testing.T) {
	for _, observation := range []domain.RuntimeObservation{
		domain.RuntimeObservationUnknown,
		domain.RuntimeObservationStarting,
		domain.RuntimeObservationStopping,
		domain.RuntimeObservationFailed,
	} {
		t.Run(runtimeObservationName(observation), func(t *testing.T) {
			repository := &runtimeReconciliationRepositoryStub{identities: []lifecycle.RuntimeIdentity{reconciliationIdentity()}}
			runtime := &runtimeReconciliationPortStub{observation: observation}
			reconciler, _ := NewRuntimeStateReconciler(repository, runtime)
			if err := reconciler.Reconcile(context.Background()); !errors.Is(err, ErrRuntimeReconciliationRequired) {
				t.Fatalf("Reconcile error = %v, want reconciliation required", err)
			}
			if len(repository.observed) != 1 || repository.observed[0] != observation {
				t.Fatalf("ambiguous observation was not persisted: %#v", repository.observed)
			}
		})
	}
}

func TestRuntimeStateReconcilerPersistsUnknownOnObserveFailure(t *testing.T) {
	repository := &runtimeReconciliationRepositoryStub{identities: []lifecycle.RuntimeIdentity{reconciliationIdentity()}}
	runtime := &runtimeReconciliationPortStub{err: errors.New("worker unavailable")}
	reconciler, _ := NewRuntimeStateReconciler(repository, runtime)
	if err := reconciler.Reconcile(context.Background()); err == nil {
		t.Fatal("expected Observe failure")
	}
	if len(repository.observed) != 1 || repository.observed[0] != domain.RuntimeObservationUnknown {
		t.Fatalf("Observe failure must persist Unknown: %#v", repository.observed)
	}
}

func TestRuntimeStateReconcilerRejectsExcessiveIdentityCount(t *testing.T) {
	identities := make([]lifecycle.RuntimeIdentity, lifecycle.MaxRuntimeInstancesPerStartup+1)
	repository := &runtimeReconciliationRepositoryStub{identities: identities}
	runtime := &runtimeReconciliationPortStub{}
	reconciler, _ := NewRuntimeStateReconciler(repository, runtime)
	if !errors.Is(reconciler.Reconcile(context.Background()), lifecycle.ErrRuntimeReconciliationLimit) {
		t.Fatal("expected bounded reconciliation error")
	}
	if len(runtime.calls) != 0 {
		t.Fatal("runtime observation must not start before count bound is checked")
	}
}
