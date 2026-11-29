package runtimeprocess

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
	"pride-plugin-module/runtimeipc"
)

type testProcessBoundary struct {
	once sync.Once
	done chan struct{}
}

func (b *testProcessBoundary) Terminate() error {
	b.once.Do(func() { close(b.done) })
	return nil
}

func (b *testProcessBoundary) Close() error { return nil }

type testIPCListener struct {
	connection  IPCConn
	expectedPID int
	accepted    bool
	closed      bool
}

func (l *testIPCListener) Accept(_ context.Context, expectedPID int) (IPCConn, error) {
	if l.accepted {
		return nil, errors.New("listener already accepted")
	}
	l.accepted = true
	l.expectedPID = expectedPID
	return l.connection, nil
}

func (l *testIPCListener) Close() error {
	l.closed = true
	return nil
}

func testRuntimeIdentity() lifecycle.RuntimeIdentity {
	return lifecycle.RuntimeIdentity{
		InstanceID: "instance-123",
		Artifact: lifecycle.RuntimeArtifact{
			PluginID:      domain.PluginID("example.worker"),
			PluginVersion: "1.2.3",
			SHA256:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
	}
}

func testSupervisorWithProcess(identity lifecycle.RuntimeIdentity, operationID string) (*Supervisor, *Process, *testProcessBoundary) {
	done := make(chan struct{})
	boundary := &testProcessBoundary{done: done}
	process := &Process{
		identity: identity,
		command:  &exec.Cmd{Process: &os.Process{Pid: 4321}},
		boundary: boundary,
		boundary: boundary,
		stdout:   newRingBuffer(MaxCapturedOutputBytes),
		stderr:   newRingBuffer(MaxCapturedOutputBytes),
		done:     done,
	}
	supervisor := NewSupervisor()
	supervisor.processes[identity] = processRecord{operationID: operationID, process: process}
	supervisor.operations[operationID] = identity
	return supervisor, process, boundary
}

func TestSupervisorAuthenticatesWorkerHandshake(t *testing.T) {
	identity := testRuntimeIdentity()
	const operationID = "operation-123"
	supervisor, process, _ := testSupervisorWithProcess(identity, operationID)
	host, worker := net.Pipe()
	defer worker.Close()

	listener := &testIPCListener{connection: host}
	workerErr := make(chan error, 1)
	go func() {
		defer worker.Close()
		hello, err := runtimeipc.ReadMessage(worker)
		if err != nil {
			workerErr <- err
			return
		}
		ready := hello
		ready.Type = runtimeipc.MessageReady
		workerErr <- runtimeipc.WriteMessage(worker, ready)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := supervisor.Authenticate(ctx, operationID, identity, listener); err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if err := <-workerErr; err != nil {
		t.Fatalf("worker handshake response: %v", err)
	}
	if listener.expectedPID != 4321 || !listener.closed {
		t.Fatalf("listener state = pid %d, closed %v", listener.expectedPID, listener.closed)
	}
	process.mu.RLock()
	ready, conn := process.ready, process.ipcConn
	process.mu.RUnlock()
	if !ready || conn == nil {
		t.Fatal("authenticated connection was not retained by the process")
	}
	if err := supervisor.Authenticate(ctx, operationID, identity, &testIPCListener{}); err != nil {
		t.Fatalf("idempotent Authenticate() error = %v", err)
	}
}

func TestSupervisorRejectsHandshakeIdentityMismatchAndTerminates(t *testing.T) {
	identity := testRuntimeIdentity()
	const operationID = "operation-456"
	supervisor, _, boundary := testSupervisorWithProcess(identity, operationID)
	host, worker := net.Pipe()
	defer worker.Close()
	listener := &testIPCListener{connection: host}

	go func() {
		defer worker.Close()
		hello, err := runtimeipc.ReadMessage(worker)
		if err != nil {
			return
		}
		ready := hello
		ready.Type = runtimeipc.MessageReady
		ready.Identity = &runtimeipc.RuntimeIdentity{
			PluginID:       "attacker.plugin",
			PluginVersion:  hello.Identity.PluginVersion,
			InstanceID:     hello.Identity.InstanceID,
			ArtifactSHA256: hello.Identity.ArtifactSHA256,
		}
		_ = runtimeipc.WriteMessage(worker, ready)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := supervisor.Authenticate(ctx, operationID, identity, listener)
	if !errors.Is(err, ErrHandshakeRejected) {
		t.Fatalf("Authenticate() error = %v, want ErrHandshakeRejected", err)
	}
	select {
	case <-boundary.done:
	case <-time.After(time.Second):
		t.Fatal("worker process was not terminated after handshake rejection")
	}
}

func TestSupervisorRejectsHandshakeForWrongOperation(t *testing.T) {
	identity := testRuntimeIdentity()
	supervisor, _, _ := testSupervisorWithProcess(identity, "expected-operation")
	err := supervisor.Authenticate(context.Background(), "other-operation", identity, &testIPCListener{})
	if !errors.Is(err, ErrProcessNotRunning) {
		t.Fatalf("Authenticate() error = %v, want ErrProcessNotRunning", err)
	}
}
