package runtimeprocess

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
)

type terminationTestBoundary struct {
	mu         sync.Mutex
	terminated int
	closed     int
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

func (b *terminationTestBoundary) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed++
	return nil
}

func (b *terminationTestBoundary) terminateCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.terminated
}

func (b *terminationTestBoundary) closeCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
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

func TestTerminateAllTerminatesButRetainsBoundaryUntilExplicitForget(t *testing.T) {
	supervisor := NewSupervisor()
	var boundaries []*terminationTestBoundary
	for _, instanceID := range []string{"runtime-z", "runtime-a"} {
		identity := terminationTestIdentity()
		identity.InstanceID = instanceID
		process, boundary := terminationTestProcess(identity)
		boundaries = append(boundaries, boundary)
		operationID := "operation-" + instanceID
		supervisor.processes[identity] = processRecord{operationID: operationID, process: process}
		supervisor.operations[operationID] = identity
	}

	if err := supervisor.TerminateAll(context.Background()); err != nil {
		t.Fatalf("TerminateAll() error = %v", err)
	}
	for i, boundary := range boundaries {
		if got := boundary.terminateCount(); got != 1 {
			t.Fatalf("boundary %d Terminate() calls = %d, want 1", i, got)
		}
	}
	if len(supervisor.processes) != len(boundaries) || len(supervisor.operations) != len(boundaries) {
		t.Fatalf("TerminateAll released ownership before containment inspection: processes=%d operations=%d",
			len(supervisor.processes), len(supervisor.operations))
	}
	for _, boundary := range boundaries {
		if got := boundary.closeCount(); got != 0 {
			t.Fatalf("boundary Close() calls before explicit release = %d, want 0", got)
		}
	}
	for identity := range supervisor.processes {
		if err := supervisor.Forget(identity); err != nil {
			t.Fatalf("Forget(%q) error = %v", identity.InstanceID, err)
		}
	}
	for i, boundary := range boundaries {
		if got := boundary.closeCount(); got != 1 {
			t.Fatalf("boundary %d Close() calls after Forget = %d, want 1", i, got)
		}
	}
}


type failingCloseBoundary struct {
	closeErr error
	closed   int
}

func (*failingCloseBoundary) Terminate() error { return nil }
func (b *failingCloseBoundary) Close() error {
	b.closed++
	return b.closeErr
}

func TestForgetRetainsOwnershipWhenBoundaryCloseFails(t *testing.T) {
	identity := terminationTestIdentity()
	supervisor := NewSupervisor()
	closeErr := errors.New("boundary handle close failed")
	process := &Process{
		identity: identity,
		boundary: &failingCloseBoundary{closeErr: closeErr},
		done:     make(chan struct{}),
	}
	close(process.done)
	supervisor.processes[identity] = processRecord{operationID: "operation-close-failure", process: process}
	supervisor.operations["operation-close-failure"] = identity

	err := supervisor.Forget(identity)
	if !errors.Is(err, closeErr) {
		t.Fatalf("Forget() error = %v, want boundary close error", err)
	}
	if len(supervisor.processes) != 1 || len(supervisor.operations) != 1 {
		t.Fatalf("Forget() discarded ownership after close failure: processes=%d operations=%d",
			len(supervisor.processes), len(supervisor.operations))
	}
	if got := process.boundary.(*failingCloseBoundary).closed; got != 1 {
		t.Fatalf("Close() calls = %d, want 1", got)
	}
}

type failingTerminationBoundary struct {
	err error
}

func (b *failingTerminationBoundary) Terminate() error { return b.err }
func (b *failingTerminationBoundary) Close() error     { return nil }

func TestTerminateAllRetainsProcessWhenTerminationIsUnconfirmed(t *testing.T) {
	identity := terminationTestIdentity()
	supervisor := NewSupervisor()
	expectedErr := errors.New("termination failed")
	process := &Process{
		identity: identity,
		boundary: &failingTerminationBoundary{err: expectedErr},
		done:     make(chan struct{}),
	}
	supervisor.processes[identity] = processRecord{operationID: "operation-failed", process: process}
	supervisor.operations["operation-failed"] = identity

	err := supervisor.TerminateAll(context.Background())
	if !errors.Is(err, expectedErr) {
		t.Fatalf("TerminateAll() error = %v, want wrapped termination failure", err)
	}
	if len(supervisor.processes) != 1 || len(supervisor.operations) != 1 {
		t.Fatalf("unconfirmed process was forgotten: processes=%d operations=%d",
			len(supervisor.processes), len(supervisor.operations))
	}
}

func TestTerminateAllDoesNotForgetReplacementProcess(t *testing.T) {
	identity := terminationTestIdentity()
	supervisor := NewSupervisor()
	oldProcess, _ := terminationTestProcess(identity)
	replacement, _ := terminationTestProcess(identity)
	supervisor.processes[identity] = processRecord{operationID: "operation-replacement", process: replacement}

	if err := supervisor.forgetOwned(identity, oldProcess, "operation-old"); err != ErrProcessStillRunning {
		t.Fatalf("forgetOwned() error = %v, want ErrProcessStillRunning", err)
	}
	if supervisor.processes[identity].process != replacement {
		t.Fatal("shutdown cleanup removed or replaced the newer process record")
	}
}
