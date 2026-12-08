//go:build linux

package linux

import (
	"context"
	"errors"
	"path"
	"testing"
)

type generationRemoverUnitReader struct {
	snapshots []SystemdUnitSnapshot
	calls     int
	err       error
}

func (r *generationRemoverUnitReader) ReadUnit(_ context.Context, name string) (SystemdUnitSnapshot, error) {
	r.calls++
	if r.err != nil {
		return SystemdUnitSnapshot{}, r.err
	}
	if len(r.snapshots) == 0 {
		return SystemdUnitSnapshot{}, errors.New("unexpected systemd unit read")
	}
	index := r.calls - 1
	if index >= len(r.snapshots) {
		index = len(r.snapshots) - 1
	}
	snapshot := r.snapshots[index]
	if snapshot.Name == "" {
		snapshot.Name = name
	}
	return snapshot, nil
}

type generationRemoverBackend struct {
	calls       int
	serviceRoot string
	runtimeName string
	err         error
}

func (b *generationRemoverBackend) RemoveContext(_ context.Context, serviceRoot, runtimeName string) error {
	b.calls++
	b.serviceRoot = serviceRoot
	b.runtimeName = runtimeName
	return b.err
}

func generationRemoverSnapshot(active string) SystemdUnitSnapshot {
	return SystemdUnitSnapshot{
		Name: "pride-host.service", ControlGroup: "/system.slice/pride-host.service",
		ActiveState: active, Delegate: true,
		DelegateControllers: []string{"cpu", "memory", "pids", "io"},
	}
}

func TestSystemdPayloadBrokerGenerationRemoverUsesExactRevokedGeneration(t *testing.T) {
	binding := ownerDeathTestBinding(CgroupBindingRevoked)
	reader := &generationRemoverUnitReader{snapshots: []SystemdUnitSnapshot{
		generationRemoverSnapshot("inactive"), generationRemoverSnapshot("inactive"),
	}}
	backend := &generationRemoverBackend{}
	remover, err := newSystemdPayloadBrokerGenerationRemover(reader, "/sys/fs/cgroup", backend)
	if err != nil {
		t.Fatal(err)
	}
	if err := remover.RemoveGeneration(context.Background(), binding); err != nil {
		t.Fatal(err)
	}
	request := CgroupProvisionRequest{
		Identity: binding.Identity, OperationID: binding.OperationID,
		HostSessionID: binding.HostSessionID, Generation: binding.Generation,
		DeploymentMode: binding.DeploymentMode, ManagerUnit: binding.ManagerUnit,
	}
	if backend.calls != 1 ||
		backend.serviceRoot != path.Join("/sys/fs/cgroup", "system.slice/pride-host.service") ||
		backend.runtimeName != runtimeCgroupName(request) || reader.calls != 2 {
		t.Fatalf("unexpected removal target or unit checks: backend=%+v reads=%d", backend, reader.calls)
	}
}

func TestSystemdPayloadBrokerGenerationRemoverRejectsActiveHost(t *testing.T) {
	binding := ownerDeathTestBinding(CgroupBindingRevoked)
	reader := &generationRemoverUnitReader{snapshots: []SystemdUnitSnapshot{generationRemoverSnapshot("active")}}
	backend := &generationRemoverBackend{}
	remover, err := newSystemdPayloadBrokerGenerationRemover(reader, "/sys/fs/cgroup", backend)
	if err != nil {
		t.Fatal(err)
	}
	if err := remover.RemoveGeneration(context.Background(), binding); !errors.Is(err, ErrPayloadBrokerGenerationRemoval) {
		t.Fatalf("expected active Host denial, got %v", err)
	}
	if backend.calls != 0 {
		t.Fatal("active Host must not trigger cgroup removal")
	}
}

func TestSystemdPayloadBrokerGenerationRemoverRejectsReadyOrRemovedBinding(t *testing.T) {
	for _, state := range []string{CgroupBindingReady, CgroupBindingRevoked} {
		binding := ownerDeathTestBinding(state)
		if state == CgroupBindingRevoked {
			binding.Removed = true
		}
		reader := &generationRemoverUnitReader{}
		backend := &generationRemoverBackend{}
		remover, err := newSystemdPayloadBrokerGenerationRemover(reader, "/sys/fs/cgroup", backend)
		if err != nil {
			t.Fatal(err)
		}
		if err := remover.RemoveGeneration(context.Background(), binding); !errors.Is(err, ErrPayloadBrokerGenerationRemoval) {
			t.Fatalf("state=%s expected invalid binding denial, got %v", state, err)
		}
		if backend.calls != 0 || reader.calls != 0 {
			t.Fatalf("state=%s must be rejected before external access", state)
		}
	}
}

func TestSystemdPayloadBrokerGenerationRemoverRechecksUnitAfterRemoval(t *testing.T) {
	binding := ownerDeathTestBinding(CgroupBindingRevoked)
	changed := generationRemoverSnapshot("inactive")
	changed.ControlGroup = "/system.slice/other-host.service"
	reader := &generationRemoverUnitReader{snapshots: []SystemdUnitSnapshot{
		generationRemoverSnapshot("inactive"), changed,
	}}
	backend := &generationRemoverBackend{}
	remover, err := newSystemdPayloadBrokerGenerationRemover(reader, "/sys/fs/cgroup", backend)
	if err != nil {
		t.Fatal(err)
	}
	if err := remover.RemoveGeneration(context.Background(), binding); !errors.Is(err, ErrPayloadBrokerGenerationRemoval) {
		t.Fatalf("expected post-removal unit identity failure, got %v", err)
	}
	if backend.calls != 1 {
		t.Fatalf("expected exact generation removal attempt, got %d", backend.calls)
	}
}

func TestSystemdPayloadBrokerGenerationRemoverPropagatesBackendFailure(t *testing.T) {
	binding := ownerDeathTestBinding(CgroupBindingRevoked)
	reader := &generationRemoverUnitReader{snapshots: []SystemdUnitSnapshot{generationRemoverSnapshot("inactive")}}
	backend := &generationRemoverBackend{err: errors.New("populated cgroup")}
	remover, err := newSystemdPayloadBrokerGenerationRemover(reader, "/sys/fs/cgroup", backend)
	if err != nil {
		t.Fatal(err)
	}
	if err := remover.RemoveGeneration(context.Background(), binding); err == nil {
		t.Fatal("expected backend failure")
	}
	if backend.calls != 1 {
		t.Fatalf("backend calls=%d want 1", backend.calls)
	}
}

func TestSystemdPayloadBrokerGenerationRemoverRejectsFailedHostWithMainPID(t *testing.T) {
	binding := ownerDeathTestBinding(CgroupBindingRevoked)
	snapshot := generationRemoverSnapshot("failed")
	snapshot.MainPID = 4321
	reader := &generationRemoverUnitReader{snapshots: []SystemdUnitSnapshot{snapshot}}
	backend := &generationRemoverBackend{}
	remover, err := newSystemdPayloadBrokerGenerationRemover(reader, "/sys/fs/cgroup", backend)
	if err != nil {
		t.Fatal(err)
	}
	if err := remover.RemoveGeneration(context.Background(), binding); !errors.Is(err, ErrPayloadBrokerGenerationRemoval) {
		t.Fatalf("expected live MainPID rejection, got %v", err)
	}
	if backend.calls != 0 {
		t.Fatal("failed unit with a live MainPID must not be cleaned")
	}
}

func TestSystemdPayloadBrokerGenerationRemoverAcceptsUnitCgroupRemovalAfterLastGeneration(t *testing.T) {
	binding := ownerDeathTestBinding(CgroupBindingRevoked)
	after := generationRemoverSnapshot("inactive")
	after.ControlGroup = ""
	reader := &generationRemoverUnitReader{snapshots: []SystemdUnitSnapshot{
		generationRemoverSnapshot("inactive"), after,
	}}
	backend := &generationRemoverBackend{}
	remover, err := newSystemdPayloadBrokerGenerationRemover(reader, "/sys/fs/cgroup", backend)
	if err != nil {
		t.Fatal(err)
	}
	if err := remover.RemoveGeneration(context.Background(), binding); err != nil {
		t.Fatalf("systemd may release the now-empty unit cgroup after the last generation is removed: %v", err)
	}
	if backend.calls != 1 {
		t.Fatalf("backend calls=%d want 1", backend.calls)
	}
}
