package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

type fakeModuleConnection struct {
	mu      sync.Mutex
	state   connectivity.State
	changed chan struct{}
}

func newFakeModuleConnection(state connectivity.State) *fakeModuleConnection {
	return &fakeModuleConnection{
		state:   state,
		changed: make(chan struct{}),
	}
}

func (c *fakeModuleConnection) Connect() {}

func (c *fakeModuleConnection) GetState() connectivity.State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func (c *fakeModuleConnection) WaitForStateChange(
	ctx context.Context,
	source connectivity.State,
) bool {
	for {
		c.mu.Lock()
		if c.state != source {
			c.mu.Unlock()
			return true
		}
		changed := c.changed
		c.mu.Unlock()

		select {
		case <-changed:
		case <-ctx.Done():
			return false
		}
	}
}

func (c *fakeModuleConnection) setState(state connectivity.State) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state == state {
		return
	}
	c.state = state
	close(c.changed)
	c.changed = make(chan struct{})
}

func TestWatchModuleReadinessTracksConnectionState(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	healthServer := health.NewServer()
	healthServer.SetServingStatus(
		aiServiceHealthName,
		healthpb.HealthCheckResponse_NOT_SERVING,
	)

	connection := newFakeModuleConnection(connectivity.Connecting)
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchModuleReadiness(ctx, connection, healthServer)
	}()

	assertHealthStatus(t, healthServer, healthpb.HealthCheckResponse_NOT_SERVING)

	connection.setState(connectivity.Ready)
	waitForHealthStatus(t, healthServer, healthpb.HealthCheckResponse_SERVING)

	connection.setState(connectivity.TransientFailure)
	waitForHealthStatus(t, healthServer, healthpb.HealthCheckResponse_NOT_SERVING)

	connection.setState(connectivity.Shutdown)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("readiness watcher did not stop after connection shutdown")
	}
	assertHealthStatus(t, healthServer, healthpb.HealthCheckResponse_NOT_SERVING)
}

func TestWatchModuleReadinessStopsOnContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	healthServer := health.NewServer()
	healthServer.SetServingStatus(
		aiServiceHealthName,
		healthpb.HealthCheckResponse_SERVING,
	)
	connection := newFakeModuleConnection(connectivity.Ready)

	done := make(chan struct{})
	go func() {
		defer close(done)
		watchModuleReadiness(ctx, connection, healthServer)
	}()

	waitForHealthStatus(t, healthServer, healthpb.HealthCheckResponse_SERVING)
	cancel()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("readiness watcher did not stop after context cancellation")
	}
	assertHealthStatus(t, healthServer, healthpb.HealthCheckResponse_NOT_SERVING)
}

func waitForHealthStatus(
	t *testing.T,
	server *health.Server,
	expected healthpb.HealthCheckResponse_ServingStatus,
) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		response, err := server.Check(
			context.Background(),
			&healthpb.HealthCheckRequest{Service: aiServiceHealthName},
		)
		if err == nil && response.GetStatus() == expected {
			return
		}
		time.Sleep(time.Millisecond)
	}
	assertHealthStatus(t, server, expected)
}

func assertHealthStatus(
	t *testing.T,
	server *health.Server,
	expected healthpb.HealthCheckResponse_ServingStatus,
) {
	t.Helper()
	response, err := server.Check(
		context.Background(),
		&healthpb.HealthCheckRequest{Service: aiServiceHealthName},
	)
	if err != nil {
		t.Fatalf("health Check() error = %v", err)
	}
	if response.GetStatus() != expected {
		t.Fatalf("health status = %v, want %v", response.GetStatus(), expected)
	}
}
