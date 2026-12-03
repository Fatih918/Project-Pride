package composition

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"pride-plugin-module/host/bootstrapendpoint"
	"pride-plugin-module/host/runtimeattachment"
)

type attachmentPreparationRepository struct {
	mu        sync.Mutex
	record    runtimeattachment.Record
	createErr error
}

func (r *attachmentPreparationRepository) Create(_ context.Context, record runtimeattachment.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.createErr != nil {
		return r.createErr
	}
	if r.record.Identity.InstanceID != "" {
		return runtimeattachment.ErrConflict
	}
	r.record = record
	return nil
}
func (r *attachmentPreparationRepository) Get(_ context.Context, id string) (runtimeattachment.Record, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.record.Identity.InstanceID != id || id == "" {
		return runtimeattachment.Record{}, runtimeattachment.ErrNotFound
	}
	return r.record, nil
}
func (r *attachmentPreparationRepository) ListActive(context.Context, int) ([]runtimeattachment.Record, error) {
	return nil, nil
}
func (r *attachmentPreparationRepository) CompareAndSwap(context.Context, runtimeattachment.Record, int64) error {
	return errors.New("not implemented")
}

type preparationEndpoint struct {
	descriptor bootstrapendpoint.Descriptor
	mu         sync.Mutex
	closed     bool
}

func (e *preparationEndpoint) Descriptor() bootstrapendpoint.Descriptor { return e.descriptor }
func (e *preparationEndpoint) AcceptPeer(context.Context) (bootstrapendpoint.PeerConnection, error) {
	return bootstrapendpoint.PeerConnection{}, errors.New("not implemented")
}
func (e *preparationEndpoint) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	return nil
}
func (e *preparationEndpoint) isClosed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closed
}

type preparationFactory struct{ endpoint bootstrapendpoint.Endpoint }

func (f *preparationFactory) Create(context.Context, bootstrapendpoint.Request) (bootstrapendpoint.Endpoint, error) {
	return f.endpoint, nil
}

func preparationRecord() runtimeattachment.Record {
	return runtimeattachment.Record{
		Identity: runtimeattachment.RuntimeIdentity{
			InstanceID:     "runtime-prepare-1",
			PluginID:       "org.example.prepare",
			PluginVersion:  "1.0.0",
			ArtifactSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
		State:                runtimeattachment.StatePreparing,
		AttachmentGeneration: 1,
		Revision:              1,
		Platform:              "linux",
		HostSessionID:         "host-session-1",
		LaunchOperationID:     "launch-operation-1",
	}
}

func newPreparationCoordinator(t *testing.T, repository *attachmentPreparationRepository, endpoint *preparationEndpoint) (*BootstrapAttachmentCoordinator, *bootstrapendpoint.Manager) {
	t.Helper()
	manager, err := bootstrapendpoint.NewManager(&preparationFactory{endpoint: endpoint})
	if err != nil {
		t.Fatal(err)
	}
	coordinator, err := NewBootstrapAttachmentCoordinator(repository, manager)
	if err != nil {
		t.Fatal(err)
	}
	coordinator.now = func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }
	return coordinator, manager
}

func TestBootstrapAttachmentCoordinatorPersistsEndpointBeforeReturning(t *testing.T) {
	endpoint := &preparationEndpoint{descriptor: bootstrapendpoint.Descriptor{
		WorkspaceLocator: "/private/runtime/runtime-prepare-1",
		EndpointLocator:  "/private/runtime/runtime-prepare-1/bootstrap.sock",
	}}
	repository := &attachmentPreparationRepository{}
	coordinator, manager := newPreparationCoordinator(t, repository, endpoint)

	got, err := coordinator.Prepare(context.Background(), preparationRecord())
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("prepared record invalid: %v", err)
	}
	if got.WorkspaceLocator != endpoint.descriptor.WorkspaceLocator || got.EndpointLocator != endpoint.descriptor.EndpointLocator {
		t.Fatalf("persisted locators = (%q, %q)", got.WorkspaceLocator, got.EndpointLocator)
	}
	persisted, err := repository.Get(context.Background(), got.Identity.InstanceID)
	if err != nil || persisted != got {
		t.Fatalf("repository record = %#v, err = %v; want %#v", persisted, err, got)
	}
	owned, descriptor, ok := manager.Get(got.Identity, got.AttachmentGeneration)
	if !ok || owned != endpoint || descriptor != endpoint.descriptor {
		t.Fatal("endpoint is not owned for the persisted attachment generation")
	}
	if endpoint.isClosed() {
		t.Fatal("endpoint was closed after successful preparation")
	}
}

func TestBootstrapAttachmentCoordinatorRollsBackEndpointWhenPersistenceFails(t *testing.T) {
	endpoint := &preparationEndpoint{descriptor: bootstrapendpoint.Descriptor{
		WorkspaceLocator: "/private/runtime/runtime-prepare-1",
		EndpointLocator:  "/private/runtime/runtime-prepare-1/bootstrap.sock",
	}}
	repository := &attachmentPreparationRepository{createErr: runtimeattachment.ErrConflict}
	coordinator, manager := newPreparationCoordinator(t, repository, endpoint)

	if _, err := coordinator.Prepare(context.Background(), preparationRecord()); !errors.Is(err, runtimeattachment.ErrConflict) {
		t.Fatalf("Prepare() error = %v, want ErrConflict", err)
	}
	if !endpoint.isClosed() || manager.Len() != 0 {
		t.Fatal("endpoint was not rolled back after durable create failed")
	}
}

func TestBootstrapAttachmentCoordinatorRejectsExistingRecordWithoutCreatingEndpoint(t *testing.T) {
	endpoint := &preparationEndpoint{descriptor: bootstrapendpoint.Descriptor{
		WorkspaceLocator: "/private/runtime/runtime-prepare-1",
		EndpointLocator:  "/private/runtime/runtime-prepare-1/bootstrap.sock",
	}}
	repository := &attachmentPreparationRepository{record: preparationRecord()}
	coordinator, manager := newPreparationCoordinator(t, repository, endpoint)

	if _, err := coordinator.Prepare(context.Background(), preparationRecord()); !errors.Is(err, ErrAttachmentAlreadyPrepared) {
		t.Fatalf("Prepare() error = %v, want ErrAttachmentAlreadyPrepared", err)
	}
	if manager.Len() != 0 || endpoint.isClosed() {
		t.Fatal("existing attachment caused endpoint creation or cleanup")
	}
}

func TestBootstrapAttachmentCoordinatorRejectsCanceledContext(t *testing.T) {
	endpoint := &preparationEndpoint{descriptor: bootstrapendpoint.Descriptor{
		WorkspaceLocator: "/private/runtime/runtime-prepare-1",
		EndpointLocator:  "/private/runtime/runtime-prepare-1/bootstrap.sock",
	}}
	repository := &attachmentPreparationRepository{}
	coordinator, manager := newPreparationCoordinator(t, repository, endpoint)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := coordinator.Prepare(ctx, preparationRecord()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Prepare() error = %v, want context.Canceled", err)
	}
	if manager.Len() != 0 || repository.record.Identity.InstanceID != "" {
		t.Fatal("canceled preparation created endpoint or durable record")
	}
}
