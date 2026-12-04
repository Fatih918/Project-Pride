package runtimeprocess

import (
	"context"
	"strings"
	"sync"
	"testing"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
)

type terminationTestBoundary struct {
	mu         sync.Mutex
	terminated int
	done       chan struct{}
}

func (b *terminationTestBoundary) Terminate() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.terminated++
	select {
	case <-b.done:
	default:
		close(b.done)
	}
	return nil
}

func (b *terminationTestBoundary) Close() error { return nil }

func (b *terminationTestBoundary) terminateCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.terminated
}

func terminationTestIdentity() lifecycle.RuntimeIdentity {
	return lifecycle.RuntimeIdentity{
		InstanceID: "runtime-termination-test",
		Artifact: lifecycle.RuntimeArtifact{
			PluginID:      domain.PluginID("org.example.termination"),
			PluginVersion: "1.0.0",
			SHA256:        strings.Repeat("a", 64),
		},
	}
}

func terminationTestProcess(identity lifecycle.RuntimeIdentity) (*Process, *terminationTestBoundary) {
	boundary := &terminationTestBoundary{done: make(chan struct{})}
	return &Process{
		identity: identity,
		boundary: boundary,
		done:     boundary.done,
	}, boundary
}

func TestTerminateOwnedTerminatesExactRegisteredProcess(t *testing.T) {
	identity := terminationTestIdentity()
	supervisor := NewSupervisor()
	process, boundary := terminationTestProcess(identity)
	supervisor.processes[identity] = processRecord{operationID: "operation-current", process: process}

	if err := supervisor.TerminateOwned(context.Background(), process, identity, "operation-current"); err != nil {
		t.Fatalf("TerminateOwned() error = %v", err)
	}
	if boundary.terminateCount() != 1 {
		t.Fatalf("Terminate() calls = %d, want 1", boundary.terminateCount())
	}
	select {
	case <-process.Done():
	default:
		t.Fatal("owned process was not confirmed exited")
	}
}

func TestTerminateOwnedRejectsStaleProcessAfterReplacement(t *testing.T) {
	identity := terminationTestIdentity()
	supervisor := NewSupervisor()
	oldProcess, oldBoundary := terminationTestProcess(identity)
	currentProcess, currentBoundary := terminationTestProcess(identity)
	supervisor.processes[identity] = processRecord{operationID: "operation-current", process: currentProcess}

	err := supervisor.TerminateOwned(context.Background(), oldProcess, identity, "operation-old")
	if err != ErrProcessStillRunning {
		t.Fatalf("TerminateOwned() error = %v, want ErrProcessStillRunning", err)
	}
	if oldBoundary.terminateCount() != 0 || currentBoundary.terminateCount() != 0 {
		t.Fatal("stale termination changed an old or current process boundary")
	}
}

func TestTerminateOwnedRejectsOperationMismatch(t *testing.T) {
	identity := terminationTestIdentity()
	supervisor := NewSupervisor()
	process, boundary := terminationTestProcess(identity)
	supervisor.processes[identity] = processRecord{operationID: "operation-current", process: process}

	err := supervisor.TerminateOwned(context.Background(), process, identity, "operation-stale")
	if err != ErrProcessStillRunning {
		t.Fatalf("TerminateOwned() error = %v, want ErrProcessStillRunning", err)
	}
	if boundary.terminateCount() != 0 {
		t.Fatal("operation mismatch terminated the process")
	}
}
