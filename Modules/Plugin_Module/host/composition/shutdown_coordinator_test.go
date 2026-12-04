package composition

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
)

type shutdownTestAdmission struct {
	events   *[]string
	stopErr  error
	drainErr error
}

func (a shutdownTestAdmission) StopAccepting() error {
	*a.events = append(*a.events, "stop-admission")
	return a.stopErr
}
func (a shutdownTestAdmission) Drain(context.Context) error {
	*a.events = append(*a.events, "drain")
	return a.drainErr
}

type shutdownTestSupervisor struct {
	events       *[]string
	gracefulErr  error
	terminateErr error
	requests     []lifecycle.RuntimeStopRequest
}

func (s *shutdownTestSupervisor) GracefulShutdown(_ context.Context, request lifecycle.RuntimeStopRequest) error {
	*s.events = append(*s.events, "graceful:"+request.Identity.InstanceID)
	s.requests = append(s.requests, request)
	return s.gracefulErr
}
func (s *shutdownTestSupervisor) TerminateAll(context.Context) error {
	*s.events = append(*s.events, "terminate-all")
	return s.terminateErr
}

type shutdownTestConnections struct{ events *[]string }

func (c shutdownTestConnections) CloseAll() { *c.events = append(*c.events, "close-connections") }

type shutdownTestEndpoints struct{ events *[]string }

func (e shutdownTestEndpoints) CloseAll() { *e.events = append(*e.events, "close-endpoints") }

type shutdownTestLock struct {
	events *[]string
	err    error
}

func (l shutdownTestLock) Close() error {
	*l.events = append(*l.events, "release-lock")
	return l.err
}

func shutdownTestRequest(instanceID, operationID string) lifecycle.RuntimeStopRequest {
	return lifecycle.RuntimeStopRequest{
		OperationID: operationID,
		Identity: lifecycle.RuntimeIdentity{
			InstanceID: instanceID,
			Artifact: lifecycle.RuntimeArtifact{
				PluginID:      domain.PluginID("example.plugin"),
				PluginVersion: "1.0.0",
				SHA256:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
		},
	}
}

func TestHostShutdownCoordinatorOrdersCleanupAndUsesForcedFallback(t *testing.T) {
	events := []string{}
	gracefulErr := errors.New("worker did not acknowledge graceful shutdown")
	supervisor := &shutdownTestSupervisor{events: &events, gracefulErr: gracefulErr}
	coordinator, err := NewHostShutdownCoordinator(
		shutdownTestAdmission{events: &events},
		supervisor,
		shutdownTestConnections{events: &events},
		shutdownTestEndpoints{events: &events},
		shutdownTestLock{events: &events},
	)
	if err != nil {
		t.Fatalf("NewHostShutdownCoordinator() error = %v", err)
	}

	report, err := coordinator.Shutdown(context.Background(), []lifecycle.RuntimeStopRequest{
		shutdownTestRequest("runtime-a", "shutdown-a"),
		shutdownTestRequest("runtime-b", "shutdown-b"),
	})
	if err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	if !report.ForcedTermination || len(report.GracefulFailures) != 2 {
		t.Fatalf("Shutdown() report = %+v, want graceful failures and forced fallback", report)
	}
	want := []string{
		"stop-admission", "drain", "close-endpoints", "close-connections",
		"graceful:runtime-a", "graceful:runtime-b", "terminate-all", "release-lock",
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("shutdown order = %v, want %v", events, want)
	}
}

func TestHostShutdownCoordinatorReturnsFailureWhenForcedTerminationFails(t *testing.T) {
	events := []string{}
	terminateErr := errors.New("process exit could not be confirmed")
	coordinator, err := NewHostShutdownCoordinator(
		shutdownTestAdmission{events: &events},
		&shutdownTestSupervisor{events: &events, terminateErr: terminateErr},
		shutdownTestConnections{events: &events},
		shutdownTestEndpoints{events: &events},
		shutdownTestLock{events: &events},
	)
	if err != nil {
		t.Fatalf("NewHostShutdownCoordinator() error = %v", err)
	}
	_, err = coordinator.Shutdown(context.Background(), nil)
	if !errors.Is(err, terminateErr) {
		t.Fatalf("Shutdown() error = %v, want termination error", err)
	}
	if events[len(events)-1] != "release-lock" {
		t.Fatalf("recovery lock was not released last: %v", events)
	}
}

func TestHostShutdownCoordinatorRejectsDuplicateRuntimeRequestsBeforeSideEffects(t *testing.T) {
	events := []string{}
	coordinator, err := NewHostShutdownCoordinator(
		shutdownTestAdmission{events: &events},
		&shutdownTestSupervisor{events: &events},
		shutdownTestConnections{events: &events},
		shutdownTestEndpoints{events: &events},
		shutdownTestLock{events: &events},
	)
	if err != nil {
		t.Fatalf("NewHostShutdownCoordinator() error = %v", err)
	}
	request := shutdownTestRequest("runtime-a", "shutdown-a")
	_, err = coordinator.Shutdown(context.Background(), []lifecycle.RuntimeStopRequest{
		request, {OperationID: "shutdown-b", Identity: request.Identity},
	})
	if !errors.Is(err, ErrInvalidHostShutdown) {
		t.Fatalf("Shutdown() error = %v, want ErrInvalidHostShutdown", err)
	}
	if len(events) != 0 {
		t.Fatalf("invalid requests caused shutdown side effects: %v", events)
	}
}
