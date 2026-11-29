package runtimeprocess

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"pride-plugin-module/lifecycle"
	"pride-plugin-module/runtimeipc"
)

func readyTestProcess(t *testing.T, operationID string) (*Supervisor, *Process, *testProcessBoundary, net.Conn, net.Conn) {
	t.Helper()
	identity := testRuntimeIdentity()
	supervisor, process, boundary := testSupervisorWithProcess(identity, "launch-operation")
	host, worker := net.Pipe()
	process.mu.Lock()
	process.ipcConn = host
	process.ready = true
	process.mu.Unlock()
	return supervisor, process, boundary, host, worker
}

func TestSupervisorGracefulShutdownAcknowledgesAndWaitsForExit(t *testing.T) {
	supervisor, process, boundary, _, worker := readyTestProcess(t, "stop-operation")
	defer worker.Close()

	workerErr := make(chan error, 1)
	go func() {
		request, err := runtimeipc.ReadMessage(worker)
		if err != nil {
			workerErr <- err
			return
		}
		if request.Type != runtimeipc.MessageShutdown ||
			request.RequestID != "stop-operation" ||
			request.Identity == nil ||
			request.Identity.PluginID != string(process.identity.Artifact.PluginID) {
			workerErr <- errors.New("unexpected shutdown request")
			return
		}
		acknowledgement := request
		acknowledgement.Type = runtimeipc.MessageShutdownAck
		if err := runtimeipc.WriteMessage(worker, acknowledgement); err != nil {
			workerErr <- err
			return
		}
		workerErr <- boundary.Terminate()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	request := lifecycle.RuntimeStopRequest{OperationID: "stop-operation", Identity: process.identity}
	if err := supervisor.GracefulShutdown(ctx, request); err != nil {
		t.Fatalf("GracefulShutdown() error = %v", err)
	}
	if err := <-workerErr; err != nil {
		t.Fatalf("worker shutdown: %v", err)
	}
	if _, ok := process.WaitError(); !ok {
		t.Fatal("shutdown returned before process exit was observed")
	}
	process.mu.RLock()
	ready, connection := process.ready, process.ipcConn
	acked, requestID := process.shutdownAcked, process.shutdownRequestID
	process.mu.RUnlock()
	if ready || connection != nil || !acked || requestID != "stop-operation" {
		t.Fatalf("process shutdown state: ready=%v connection=%v acked=%v requestID=%q",
			ready, connection != nil, acked, requestID)
	}
}

func TestSupervisorGracefulShutdownTimeoutAllowsForcedTermination(t *testing.T) {
	supervisor, process, _, _, worker := readyTestProcess(t, "stop-timeout")
	defer worker.Close()

	workerRead := make(chan error, 1)
	go func() {
		message, err := runtimeipc.ReadMessage(worker)
		if err == nil && message.Type != runtimeipc.MessageShutdown {
			err = runtimeipc.ErrInvalidMessage
		}
		workerRead <- err
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	request := lifecycle.RuntimeStopRequest{OperationID: "stop-timeout", Identity: process.identity}
	err := supervisor.GracefulShutdown(ctx, request)
	var failure lifecycle.RuntimeFailure
	if !errors.As(err, &failure) || failure.Code != lifecycle.RuntimeFailureStopTimedOut {
		t.Fatalf("GracefulShutdown() error = %v, want stop-timeout RuntimeFailure", err)
	}
	if err := <-workerRead; err != nil {
		t.Fatalf("worker did not receive shutdown request: %v", err)
	}
	select {
	case <-process.Done():
		t.Fatal("graceful shutdown timeout unexpectedly terminated the worker")
	default:
	}

	terminateCtx, terminateCancel := context.WithTimeout(context.Background(), time.Second)
	defer terminateCancel()
	if err := supervisor.Terminate(terminateCtx, process.identity); err != nil {
		t.Fatalf("Terminate() fallback error = %v", err)
	}
	if _, ok := process.WaitError(); !ok {
		t.Fatal("forced termination did not reap the process")
	}
}

func TestSupervisorGracefulShutdownRejectsMismatchedAcknowledgement(t *testing.T) {
	supervisor, process, _, _, worker := readyTestProcess(t, "stop-mismatch")
	defer worker.Close()

	go func() {
		request, err := runtimeipc.ReadMessage(worker)
		if err != nil {
			return
		}
		acknowledgement := request
		acknowledgement.Type = runtimeipc.MessageShutdownAck
		acknowledgement.RequestID = "different-operation"
		_ = runtimeipc.WriteMessage(worker, acknowledgement)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	request := lifecycle.RuntimeStopRequest{OperationID: "stop-mismatch", Identity: process.identity}
	err := supervisor.GracefulShutdown(ctx, request)
	if !errors.Is(err, ErrShutdownRejected) {
		t.Fatalf("GracefulShutdown() error = %v, want ErrShutdownRejected", err)
	}
	var failure lifecycle.RuntimeFailure
	if !errors.As(err, &failure) || failure.Code != lifecycle.RuntimeFailureOutcomeUnknown {
		t.Fatalf("GracefulShutdown() error = %v, want outcome-unknown classification", err)
	}
	select {
	case <-process.Done():
		t.Fatal("invalid acknowledgement must not be treated as confirmed process termination")
	default:
	}
}

func TestSupervisorGracefulShutdownIsIdempotentAfterExit(t *testing.T) {
	supervisor, process, boundary, _, worker := readyTestProcess(t, "stop-replay")
	defer worker.Close()
	if err := boundary.Terminate(); err != nil {
		t.Fatal(err)
	}
	request := lifecycle.RuntimeStopRequest{OperationID: "stop-replay", Identity: process.identity}
	if err := supervisor.GracefulShutdown(context.Background(), request); err != nil {
		t.Fatalf("GracefulShutdown() replay error = %v", err)
	}
}
