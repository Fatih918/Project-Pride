package composition

import (
	"context"
	"errors"
	"testing"
	"time"

	"pride-plugin-module/host/runtimeattachment"
)

type spawnTestRepository struct {
	record runtimeattachment.Record
}

func (r *spawnTestRepository) Create(context.Context, runtimeattachment.Record) error { return nil }
func (r *spawnTestRepository) Get(_ context.Context, _ string) (runtimeattachment.Record, error) {
	return r.record, nil
}
func (r *spawnTestRepository) ListActive(context.Context, int) ([]runtimeattachment.Record, error) {
	return nil, nil
}
func (r *spawnTestRepository) CompareAndSwap(_ context.Context, next runtimeattachment.Record, expected int64) error {
	if r.record.Revision != expected {
		return runtimeattachment.ErrConflict
	}
	r.record = next
	return nil
}

type spawnTestHandle int64

func (p spawnTestHandle) PID() int64 { return int64(p) }

type spawnTestIdentityPort struct {
	locator runtimeattachment.ProcessLocator
	err     error
}

func (p spawnTestIdentityPort) Capture(context.Context, runtimeattachment.ProcessHandle, string) (runtimeattachment.ProcessLocator, error) {
	return p.locator, p.err
}
func (p spawnTestIdentityPort) Verify(context.Context, runtimeattachment.ProcessLocator) (runtimeattachment.ProcessPresence, error) {
	return runtimeattachment.ProcessUnknown, nil
}

func validPreparingAttachment() runtimeattachment.Record {
	now := time.Date(2026, 12, 4, 7, 0, 0, 0, time.UTC)
	return runtimeattachment.Record{
		Identity: runtimeattachment.RuntimeIdentity{
			InstanceID: "instance-1", PluginID: "plugin-1", PluginVersion: "1.0.0",
			ArtifactSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
		State: runtimeattachment.StatePreparing, AttachmentGeneration: 1, Revision: 1,
		Platform: "linux", HostSessionID: "host-session-1",
		WorkspaceLocator: "workspace://instance-1", EndpointLocator: "endpoint://instance-1",
		LaunchOperationID: "launch-1", CreatedAt: now, UpdatedAt: now,
	}
}

func validSpawnLocator() runtimeattachment.ProcessLocator {
	return runtimeattachment.ProcessLocator{
		PID: 1234, ProcessGeneration: "boot:123", OSIdentity: "1000",
		ExecutableIdentity: "device:inode:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
}

func TestRuntimeSpawnCoordinatorPersistsVerifiedSpawn(t *testing.T) {
	repository := &spawnTestRepository{record: validPreparingAttachment()}
	coordinator, err := NewRuntimeSpawnCoordinator(repository, spawnTestIdentityPort{locator: validSpawnLocator()})
	if err != nil {
		t.Fatal(err)
	}

	got, err := coordinator.MarkSpawned(context.Background(), repository.record.Identity, 1, "launch-1", spawnTestHandle(1234),
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil {
		t.Fatalf("MarkSpawned() error = %v", err)
	}
	if got.State != runtimeattachment.StateSpawned || got.Revision != 2 || got.Process.PID != 1234 {
		t.Fatalf("unexpected persisted attachment: %+v", got)
	}
	if repository.record != got {
		t.Fatal("spawned record was not committed to repository")
	}
}

func TestRuntimeSpawnCoordinatorRejectsWrongLaunchOperation(t *testing.T) {
	repository := &spawnTestRepository{record: validPreparingAttachment()}
	coordinator, _ := NewRuntimeSpawnCoordinator(repository, spawnTestIdentityPort{locator: validSpawnLocator()})
	_, err := coordinator.MarkSpawned(context.Background(), repository.record.Identity, 1, "other-launch", spawnTestHandle(1234),
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if !errors.Is(err, ErrLaunchOperationMismatch) {
		t.Fatalf("MarkSpawned() error = %v, want operation mismatch", err)
	}
	if repository.record.State != runtimeattachment.StatePreparing {
		t.Fatal("attachment changed after operation mismatch")
	}
}

func TestRuntimeSpawnCoordinatorDoesNotPersistWhenIdentityCaptureFails(t *testing.T) {
	repository := &spawnTestRepository{record: validPreparingAttachment()}
	coordinator, _ := NewRuntimeSpawnCoordinator(repository, spawnTestIdentityPort{err: errors.New("capture failed")})
	_, err := coordinator.MarkSpawned(context.Background(), repository.record.Identity, 1, "launch-1", spawnTestHandle(1234),
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err == nil {
		t.Fatal("MarkSpawned() succeeded after process identity capture failed")
	}
	if repository.record.State != runtimeattachment.StatePreparing || repository.record.Revision != 1 {
		t.Fatal("attachment changed after identity capture failure")
	}
}
