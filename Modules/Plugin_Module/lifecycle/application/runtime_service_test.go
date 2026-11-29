package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
)

type runtimeTargetResolverStub struct {
	target  lifecycle.RuntimeTarget
	calls   int
	version string
	err     error
}

func (s *runtimeTargetResolverStub) ResolveRuntimeTarget(_ context.Context, _ domain.PluginID, version string) (lifecycle.RuntimeTarget, error) {
	s.calls++
	s.version = version
	return s.target, s.err
}

type runtimeInstanceIDStub struct {
	id  string
	err error
}

func (s runtimeInstanceIDStub) NewRuntimeInstanceID(context.Context) (string, error) {
	return s.id, s.err
}

type fakeRuntimePort struct {
	startInstance        lifecycle.RuntimeInstance
	startErr             error
	stopObservation      domain.RuntimeObservation
	stopErr              error
	terminateObservation domain.RuntimeObservation
	terminateErr         error
	startCalls           int
	stopCalls            int
	terminateCalls       int
	lastStart            lifecycle.RuntimeStartRequest
	lastStop             lifecycle.RuntimeStopRequest
}

func (f *fakeRuntimePort) Start(_ context.Context, request lifecycle.RuntimeStartRequest) (lifecycle.RuntimeInstance, error) {
	f.startCalls++
	f.lastStart = request
	if f.startErr != nil {
		return lifecycle.RuntimeInstance{}, f.startErr
	}
	if f.startInstance.Identity.InstanceID == "" {
		f.startInstance = lifecycle.RuntimeInstance{Identity: request.Identity, Observation: domain.RuntimeObservationRunning}
	}
	return f.startInstance, nil
}

func (f *fakeRuntimePort) Stop(_ context.Context, request lifecycle.RuntimeStopRequest) (domain.RuntimeObservation, error) {
	f.stopCalls++
	f.lastStop = request
	return f.stopObservation, f.stopErr
}

func (f *fakeRuntimePort) Terminate(_ context.Context, _ lifecycle.RuntimeTerminateRequest) (domain.RuntimeObservation, error) {
	f.terminateCalls++
	return f.terminateObservation, f.terminateErr
}

func (f *fakeRuntimePort) Observe(context.Context, lifecycle.RuntimeObserveRequest) (domain.RuntimeObservation, error) {
	return domain.RuntimeObservationUnknown, nil
}

func newRuntimeServiceTest(t *testing.T, action domain.LifecycleAction, repository *repositoryStub, runtime *fakeRuntimePort) (*RuntimeService, *authorizationStub, *runtimeTargetResolverStub) {
	t.Helper()
	base := newTestService(t, repository, &authorizationStub{})
	now := base.now()
	target := lifecycle.RuntimeTarget{
		Target: lifecycle.SelectedTarget{
			PluginID:      domain.PluginID("example.plugin"),
			PluginVersion: "1.2.3",
			PermissionIDs: []string{"filesystem.read", "network.request"},
		},
		ArtifactSHA256:      "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		ConfigurationRef:    "runtime-config-1",
		IsolationProfileRef: "isolation-profile-1",
	}
	resolver := &runtimeTargetResolverStub{target: target}
	ids := runtimeInstanceIDStub{id: "host-instance-1"}
	authorization := &authorizationStub{decision: lifecycle.AuthorizationDecision{
		Allowed: true, DecisionID: "decision-runtime-1", PolicyRevision: "policy-9",
		EvaluatedAt: now, ReasonCode: "POLICY_ALLOWED",
	}}
	service, err := NewRuntimeService(resolver, ids, authorization, repository, runtime)
	if err != nil {
		t.Fatalf("NewRuntimeService() error = %v", err)
	}
	service.now = func() time.Time { return now }
	if action == domain.LifecycleActionStart {
		repository.record.DesiredState = domain.LifecycleDesiredStateEnabled
		repository.record.RuntimeIntent = domain.RuntimeIntentStopped
		repository.record.RuntimeObservation = domain.RuntimeObservationStopped
	}
	return service, authorization, resolver
}

func TestRuntimeServiceStartUsesVerifiedIdentityAndCommitsOnlyAfterReadiness(t *testing.T) {
	repository := &repositoryStub{}
	runtime := &fakeRuntimePort{}
	service, authorization, _ := newRuntimeServiceTest(t, domain.LifecycleActionStart, repository, runtime)

	result, err := service.Execute(context.Background(), Request{
		OperationID: "runtime-start-1", PrincipalID: "principal-1",
		PluginID: "example.plugin", Action: domain.LifecycleActionStart,
	})
	if err != nil {
		t.Fatalf("Execute(Start) error = %v", err)
	}
	if runtime.startCalls != 1 || runtime.lastStart.Identity.InstanceID != "host-instance-1" {
		t.Fatalf("unexpected RuntimePort Start request: %+v", runtime.lastStart)
	}
	if runtime.lastStart.ConfigurationRef != "runtime-config-1" || runtime.lastStart.IsolationProfileRef != "isolation-profile-1" {
		t.Fatalf("runtime launch references not forwarded: %+v", runtime.lastStart)
	}
	if result.Record.RuntimeIntent != domain.RuntimeIntentStarted || result.Record.RuntimeObservation != domain.RuntimeObservationRunning {
		t.Fatalf("runtime state not committed after readiness: %+v", result.Record)
	}
	if result.Operation.Phase != domain.LifecycleOperationPhaseSucceeded || !result.HasRecord {
		t.Fatalf("unexpected result: %+v", result)
	}
	if authorization.calls != 1 {
		t.Fatalf("authorization calls = %d, want 1", authorization.calls)
	}
}

func TestRuntimeServiceStopUsesExactPersistedIdentity(t *testing.T) {
	repository := &repositoryStub{}
	serviceBase := newTestService(t, repository, &authorizationStub{})
	now := serviceBase.now()
	identity := lifecycle.RuntimeIdentity{
		InstanceID: "active-instance",
		Artifact: lifecycle.RuntimeArtifact{
			PluginID: "example.plugin", PluginVersion: "1.2.3",
			SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		},
	}
	repository.runtimeIdentity = &identity
	repository.record.RuntimeIntent = domain.RuntimeIntentStarted
	repository.record.RuntimeObservation = domain.RuntimeObservationRunning
	runtime := &fakeRuntimePort{stopObservation: domain.RuntimeObservationStopped}
	service, authorization, resolver := newRuntimeServiceTest(t, domain.LifecycleActionStop, repository, runtime)
	service.now = func() time.Time { return now }

	result, err := service.Execute(context.Background(), Request{
		OperationID: "runtime-stop-1", PrincipalID: "principal-1",
		PluginID: "example.plugin", Action: domain.LifecycleActionStop,
	})
	if err != nil {
		t.Fatalf("Execute(Stop) error = %v", err)
	}
	if resolver.version != "1.2.3" {
		t.Fatalf("Stop resolved version %q, want exact active version", resolver.version)
	}
	if runtime.stopCalls != 1 || runtime.lastStop.Identity != identity {
		t.Fatalf("Stop did not target exact runtime identity: %+v", runtime.lastStop)
	}
	if result.Record.RuntimeIntent != domain.RuntimeIntentStopped || result.Record.RuntimeObservation != domain.RuntimeObservationStopped {
		t.Fatalf("Stop state not committed: %+v", result.Record)
	}
	if repository.runtimeIdentity != nil {
		t.Fatal("stopped runtime identity must be cleared")
	}
	if authorization.calls != 1 {
		t.Fatalf("authorization calls = %d, want 1", authorization.calls)
	}
}

func TestRuntimeServiceStopFallsBackToForcedTerminationAfterTimeout(t *testing.T) {
	repository := &repositoryStub{}
	newTestService(t, repository, &authorizationStub{})
	identity := lifecycle.RuntimeIdentity{
		InstanceID: "active-instance",
		Artifact: lifecycle.RuntimeArtifact{
			PluginID: "example.plugin", PluginVersion: "1.2.3",
			SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		},
	}
	repository.runtimeIdentity = &identity
	repository.record.RuntimeIntent = domain.RuntimeIntentStarted
	repository.record.RuntimeObservation = domain.RuntimeObservationRunning
	runtime := &fakeRuntimePort{
		stopErr:              lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureStopTimedOut},
		terminateObservation: domain.RuntimeObservationStopped,
	}
	service, _, _ := newRuntimeServiceTest(t, domain.LifecycleActionStop, repository, runtime)

	_, err := service.Execute(context.Background(), Request{
		OperationID: "runtime-stop-timeout", PrincipalID: "principal-1",
		PluginID: "example.plugin", Action: domain.LifecycleActionStop,
	})
	if err != nil {
		t.Fatalf("Execute(Stop timeout fallback) error = %v", err)
	}
	if runtime.stopCalls != 1 || runtime.terminateCalls != 1 {
		t.Fatalf("Stop/Terminate calls = %d/%d, want 1/1", runtime.stopCalls, runtime.terminateCalls)
	}
}

func TestRuntimeServiceStartUnknownOutcomeRequiresRecovery(t *testing.T) {
	repository := &repositoryStub{}
	runtime := &fakeRuntimePort{startErr: lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}}
	service, _, _ := newRuntimeServiceTest(t, domain.LifecycleActionStart, repository, runtime)

	_, err := service.Execute(context.Background(), Request{
		OperationID: "runtime-start-unknown", PrincipalID: "principal-1",
		PluginID: "example.plugin", Action: domain.LifecycleActionStart,
	})
	if !errors.Is(err, lifecycle.ErrRecoveryRequired) {
		t.Fatalf("Execute(Start unknown) error = %v, want recovery required", err)
	}
	if repository.failureCode != failureRuntimeOutcomeUnknown {
		t.Fatalf("recovery code = %q", repository.failureCode)
	}
	if runtime.startCalls != 1 {
		t.Fatalf("RuntimePort Start calls = %d, want 1", runtime.startCalls)
	}
}

func TestRuntimeServiceDoesNotStartDisabledPlugin(t *testing.T) {
	repository := &repositoryStub{}
	repository.record.DesiredState = domain.LifecycleDesiredStateDisabled
	runtime := &fakeRuntimePort{}
	service, _, _ := newRuntimeServiceTest(t, domain.LifecycleActionStop, repository, runtime)
	repository.record.DesiredState = domain.LifecycleDesiredStateDisabled

	_, err := service.Execute(context.Background(), Request{
		OperationID: "runtime-start-disabled", PrincipalID: "principal-1",
		PluginID: "example.plugin", Action: domain.LifecycleActionStart,
	})
	if err == nil {
		t.Fatal("Start accepted for Disabled Plugin")
	}
	if runtime.startCalls != 0 {
		t.Fatal("RuntimePort must not be called for Disabled Plugin")
	}
}

func TestRuntimeServiceDoesNotRestartUnknownPriorRuntime(t *testing.T) {
	repository := &repositoryStub{priorRuntimeStart: true}
	runtime := &fakeRuntimePort{}
	service, _, _ := newRuntimeServiceTest(t, domain.LifecycleActionStart, repository, runtime)
	repository.record.RuntimeObservation = domain.RuntimeObservationUnknown
	repository.record.RuntimeIntent = domain.RuntimeIntentStopped

	_, err := service.Execute(context.Background(), Request{
		OperationID: "runtime-start-after-recovery", PrincipalID: "principal-1",
		PluginID: "example.plugin", Action: domain.LifecycleActionStart,
	})
	if !errors.Is(err, lifecycle.ErrRecoveryRequired) {
		t.Fatalf("Execute(Start after unresolved prior runtime) error = %v, want recovery required", err)
	}
	if runtime.startCalls != 0 {
		t.Fatal("RuntimePort Start must not run before unresolved prior runtime is reconciled")
	}
}

func TestRuntimeServiceRejectsInvalidRuntimeRequestBeforePorts(t *testing.T) {
	repository := &repositoryStub{}
	runtime := &fakeRuntimePort{}
	service, authorization, _ := newRuntimeServiceTest(t, domain.LifecycleActionStart, repository, runtime)
	_, err := service.Execute(context.Background(), Request{
		OperationID: "runtime-invalid", PrincipalID: "principal-1",
		PluginID: "example.plugin", Action: domain.LifecycleActionEnable,
	})
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("Execute(invalid action) error = %v", err)
	}
	if authorization.calls != 0 || runtime.startCalls != 0 || len(repository.events) != 0 {
		t.Fatal("invalid runtime request reached dependencies")
	}
}
