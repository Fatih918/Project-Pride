package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeGRPCServerStopper struct {
	gracefulStop func()
	stop         func()
}

func (s *fakeGRPCServerStopper) GracefulStop() {
	s.gracefulStop()
}

func (s *fakeGRPCServerStopper) Stop() {
	s.stop()
}

func TestShutdownGRPCServerCompletesGracefully(t *testing.T) {
	stopCalled := false
	server := &fakeGRPCServerStopper{
		gracefulStop: func() {},
		stop: func() {
			stopCalled = true
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if err := shutdownGRPCServer(ctx, server); err != nil {
		t.Fatalf("shutdownGRPCServer() error = %v", err)
	}
	if stopCalled {
		t.Fatal("Stop() was called despite graceful shutdown completing")
	}
}

func TestShutdownGRPCServerForcesStopAfterDeadline(t *testing.T) {
	stopCalled := false
	unblock := make(chan struct{})
	server := &fakeGRPCServerStopper{
		gracefulStop: func() {
			<-unblock
		},
		stop: func() {
			stopCalled = true
			close(unblock)
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	err := shutdownGRPCServer(ctx, server)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdownGRPCServer() error = %v, want context deadline exceeded", err)
	}
	if !stopCalled {
		t.Fatal("Stop() was not called after the shutdown deadline")
	}
}

func TestShutdownGRPCServerRejectsNilContext(t *testing.T) {
	server := &fakeGRPCServerStopper{
		gracefulStop: func() {},
		stop:         func() {},
	}
	if err := shutdownGRPCServer(nil, server); err == nil {
		t.Fatal("expected nil context to be rejected")
	}
}

func TestShutdownGRPCServerRejectsNilServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if err := shutdownGRPCServer(ctx, nil); err == nil {
		t.Fatal("expected nil server to be rejected")
	}
}
