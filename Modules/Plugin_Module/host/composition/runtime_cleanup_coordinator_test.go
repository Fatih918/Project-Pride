package composition

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"pride-plugin-module/host/bootstrapendpoint"
	"pride-plugin-module/host/bootstraptransport"
	"pride-plugin-module/host/runtimeattachment"
	"pride-plugin-module/lifecycle"
	"pride-plugin-module/runtimeprocess"
)

type cleanupBindingRevoker struct {
	calls int
	err   error
}

func (r *cleanupBindingRevoker) RevokeAfterContainmentEmpty(context.Context, runtimeattachment.Record) error {
	r.calls++
	return r.err
}

type cleanupBindingPublisher struct {
	calls int
	err   error
}

func (p *cleanupBindingPublisher) PublishAfterBindingChange(context.Context) error {
	p.calls++
	return p.err
}

type cleanupContainmentPort struct {
	snapshot runtimeattachment.ContainmentSnapshot
	err      error
	calls    int
}

func (p *cleanupContainmentPort) InspectContainment(_ context.Context, _ runtimeattachment.Record) (runtimeattachment.ContainmentSnapshot, error) {
	p.calls++
	return p.snapshot, p.err
}

func emptyCleanupContainment() runtimeattachment.ContainmentSnapshot {
	return runtimeattachment.ContainmentSnapshot{
		RuntimeBoundary: runtimeattachment.ContainmentEmpty,
		PayloadBoundary: runtimeattachment.ContainmentEmpty,
		ObservedAt:      time.Now().UTC(),
	}
}

type cleanupRepository struct {
	record runtimeattachment.Record
}

func (r *cleanupRepository) Create(context.Context, runtimeattachment.Record) error {
	return errors.New("not implemented")
}
func (r *cleanupRepository) Get(context.Context, string) (runtimeattachment.Record, error) {
	return r.record, nil
}
func (r *cleanupRepository) ListActive(context.Context, int) ([]runtimeattachment.Record, error) {
	return nil, nil
}
func (r *cleanupRepository) CompareAndSwap(_ context.Context, next runtimeattachment.Record, revision int64) error {
	if revision != r.record.Revision {
		return runtimeattachment.ErrConflict
	}
	if next.Revision != revision+1 || next.Identity != r.record.Identity ||
		next.AttachmentGeneration != r.record.AttachmentGeneration {
		return runtimeattachment.ErrInvalidTransition
	}
	if err := next.Validate(); err != nil {
		return err
	}
	r.record = next
	return nil
}

type cleanupSupervisor struct {
	owned        bool
	terminateErr error
	terminates   int
	forgets      int
}

func (s *cleanupSupervisor) OwnsProcess(*runtimeprocess.Process, lifecycle.RuntimeIdentity, string) bool {
	return s.owned
}
func (s *cleanupSupervisor) TerminateOwned(context.Context, *runtimeprocess.Process, lifecycle.RuntimeIdentity, string) error {
	s.terminates++
	return s.terminateErr
}
func (s *cleanupSupervisor) Forget(lifecycle.RuntimeIdentity) error {
	s.forgets++
	return nil
}

type cleanupEndpoint struct {
	descriptor bootstrapendpoint.Descriptor
	closed     bool
}

func (e *cleanupEndpoint) Descriptor() bootstrapendpoint.Descriptor { return e.descriptor }
func (e *cleanupEndpoint) AcceptPeer(context.Context) (bootstrapendpoint.PeerConnection, error) {
	return bootstrapendpoint.PeerConnection{}, errors.New("not implemented")
}
func (e *cleanupEndpoint) Close() error { e.closed = true; return nil }

type cleanupFactory struct{ endpoint bootstrapendpoint.Endpoint }

func (f *cleanupFactory) Create(context.Context, bootstrapendpoint.Request) (bootstrapendpoint.Endpoint, error) {
	return f.endpoint, nil
}

func cleanupRecord() runtimeattachment.Record {
	record := authenticatedAttachment()
	record.Process = runtimeattachment.ProcessLocator{
		PID: 1234, ProcessGeneration: "start-1234",
		OSIdentity: "uid:1000", ExecutableIdentity: "sha256:bootstrap",
	}
	return record
}

func newCleanupCoordinator(t *testing.T, record runtimeattachment.Record, supervisor *cleanupSupervisor) (
	*RuntimeCleanupCoordinator, *cleanupRepository, *cleanupEndpoint,
	*AuthenticatedBootstrapConnection, *bootstraptransport.Connection, net.Conn,
) {
	t.Helper()
	repository := &cleanupRepository{record: record}
	sessions, err := NewBootstrapSessionCoordinator(repository)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := &cleanupEndpoint{descriptor: bootstrapendpoint.Descriptor{
		WorkspaceLocator: "/private/runtime/" + record.Identity.InstanceID,
		EndpointLocator:  "/private/runtime/" + record.Identity.InstanceID + "/bootstrap.sock",
	}}
	endpoints, err := bootstrapendpoint.NewManager(&cleanupFactory{endpoint: endpoint})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := endpoints.Create(context.Background(), bootstrapendpoint.Request{
		Identity: record.Identity, AttachmentGeneration: record.AttachmentGeneration,
		Platform: bootstrapendpoint.PlatformLinux,
	}); err != nil {
		t.Fatal(err)
	}
	containment := &cleanupContainmentPort{snapshot: emptyCleanupContainment()}
	coordinator, err := NewRuntimeCleanupCoordinator(repository, sessions, supervisor, endpoints, containment)
	if err != nil {
		t.Fatal(err)
	}
	handoff, _, peer := coordinatorConnection(t)
	transport := handoff.connection
	if err := sessions.Adopt(context.Background(), handoff); err != nil {
		t.Fatal(err)
	}
	return coordinator, repository, endpoint, handoff, transport, peer
}

func TestRuntimeCleanupCoordinatorReleasesExactDisconnectedRuntime(t *testing.T) {
	record := cleanupRecord()
	supervisor := &cleanupSupervisor{owned: true}
	coordinator, repository, endpoint, _, transport, peer := newCleanupCoordinator(t, record, supervisor)
	defer peer.Close()

	changed, err := coordinator.DisconnectAndCleanup(context.Background(), record.Identity,
		record.AttachmentGeneration, transport, &runtimeprocess.Process{})
	if err != nil || !changed {
		t.Fatalf("DisconnectAndCleanup() = (%v, %v), want (true, nil)", changed, err)
	}
	if repository.record.State != runtimeattachment.StateReleased || repository.record.Revision != record.Revision+2 {
		t.Fatalf("record = state %s revision %d, want RELEASED revision %d",
			repository.record.State, repository.record.Revision, record.Revision+2)
	}
	if !endpoint.closed || supervisor.terminates != 1 || supervisor.forgets != 1 {
		t.Fatal("cleanup did not terminate, forget, and close the exact runtime resources")
	}
}

func TestRuntimeCleanupCoordinatorStaleDisconnectDoesNotTerminateReplacement(t *testing.T) {
	record := cleanupRecord()
	supervisor := &cleanupSupervisor{owned: true}
	coordinator, repository, endpoint, _, _, peer := newCleanupCoordinator(t, record, supervisor)
	defer peer.Close()

	expected := &bootstraptransport.Connection{}
	changed, err := coordinator.DisconnectAndCleanup(context.Background(), record.Identity,
		record.AttachmentGeneration, expected, &runtimeprocess.Process{})
	if err != nil || changed {
		t.Fatalf("stale DisconnectAndCleanup() = (%v, %v), want (false, nil)", changed, err)
	}
	if repository.record.State != runtimeattachment.StateAuthenticated ||
		supervisor.terminates != 0 || supervisor.forgets != 0 || endpoint.closed {
		t.Fatal("stale disconnect changed the live runtime")
	}
}

func TestRuntimeCleanupCoordinatorRetriesFromReleasing(t *testing.T) {
	record := cleanupRecord()
	supervisor := &cleanupSupervisor{owned: true, terminateErr: errors.New("termination unavailable")}
	coordinator, repository, endpoint, _, transport, peer := newCleanupCoordinator(t, record, supervisor)
	defer peer.Close()
	process := &runtimeprocess.Process{}

	changed, err := coordinator.DisconnectAndCleanup(context.Background(), record.Identity,
		record.AttachmentGeneration, transport, process)
	if err == nil || changed {
		t.Fatalf("first cleanup = (%v, %v), want (false, error)", changed, err)
	}
	if repository.record.State != runtimeattachment.StateReleasing || endpoint.closed {
		t.Fatal("failed termination did not preserve RELEASING state and endpoint")
	}

	supervisor.terminateErr = nil
	changed, err = coordinator.DisconnectAndCleanup(context.Background(), record.Identity,
		record.AttachmentGeneration, transport, process)
	if err != nil || !changed {
		t.Fatalf("retry cleanup = (%v, %v), want (true, nil)", changed, err)
	}
	if repository.record.State != runtimeattachment.StateReleased || !endpoint.closed ||
		supervisor.terminates != 2 || supervisor.forgets != 1 {
		t.Fatal("retry did not finish process and endpoint cleanup")
	}
}

func TestRuntimeCleanupCoordinatorRejectsProcessOwnershipMismatch(t *testing.T) {
	record := cleanupRecord()
	supervisor := &cleanupSupervisor{owned: false}
	coordinator, repository, endpoint, _, transport, peer := newCleanupCoordinator(t, record, supervisor)
	defer peer.Close()

	changed, err := coordinator.DisconnectAndCleanup(context.Background(), record.Identity,
		record.AttachmentGeneration, transport, &runtimeprocess.Process{})
	if !errors.Is(err, ErrRuntimeCleanupOwnershipMismatch) || changed {
		t.Fatalf("cleanup = (%v, %v), want (false, ownership mismatch)", changed, err)
	}
	if repository.record.State != runtimeattachment.StateReleasing || endpoint.closed ||
		supervisor.terminates != 0 {
		t.Fatal("ownership mismatch did not fail closed after disconnect")
	}
}

func TestRuntimeCleanupCoordinatorRejectsCanceledContext(t *testing.T) {
	record := cleanupRecord()
	supervisor := &cleanupSupervisor{owned: true}
	coordinator, repository, endpoint, _, transport, peer := newCleanupCoordinator(t, record, supervisor)
	defer peer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	changed, err := coordinator.DisconnectAndCleanup(ctx, record.Identity,
		record.AttachmentGeneration, transport, &runtimeprocess.Process{})
	if !errors.Is(err, context.Canceled) || changed {
		t.Fatalf("cleanup = (%v, %v), want (false, context.Canceled)", changed, err)
	}
	if repository.record.State != runtimeattachment.StateAuthenticated || endpoint.closed {
		t.Fatal("canceled cleanup changed runtime state")
	}
}

func TestRuntimeCleanupCoordinatorKeepsReleasingWhenPayloadSubtreePopulated(t *testing.T) {
	record := cleanupRecord()
	supervisor := &cleanupSupervisor{owned: true}
	coordinator, repository, endpoint, _, transport, peer := newCleanupCoordinator(t, record, supervisor)
	defer peer.Close()
	snapshot := emptyCleanupContainment()
	snapshot.PayloadBoundary = runtimeattachment.ContainmentPopulated
	coordinator.containment = &cleanupContainmentPort{snapshot: snapshot}

	changed, err := coordinator.DisconnectAndCleanup(context.Background(), record.Identity,
		record.AttachmentGeneration, transport, &runtimeprocess.Process{})
	if !errors.Is(err, runtimeattachment.ErrContainmentEvidenceRequired) || changed {
		t.Fatalf("cleanup = (%v, %v), want (false, containment evidence required)", changed, err)
	}
	if repository.record.State != runtimeattachment.StateReleasing {
		t.Fatalf("record state = %s, want RELEASING", repository.record.State)
	}
	if supervisor.terminates != 1 || supervisor.forgets != 0 || !endpoint.closed {
		t.Fatal("cleanup must retain supervisor ownership when containment is not proven empty")
	}
}

func TestRuntimeCleanupCoordinatorRequiresContainmentAdapter(t *testing.T) {
	record := cleanupRecord()
	supervisor := &cleanupSupervisor{owned: true}
	coordinator, repository, _, _, transport, peer := newCleanupCoordinator(t, record, supervisor)
	defer peer.Close()
	coordinator.containment = nil

	changed, err := coordinator.DisconnectAndCleanup(context.Background(), record.Identity,
		record.AttachmentGeneration, transport, &runtimeprocess.Process{})
	if !errors.Is(err, runtimeattachment.ErrContainmentEvidenceRequired) || changed {
		t.Fatalf("cleanup = (%v, %v), want containment evidence required", changed, err)
	}
	if repository.record.State != runtimeattachment.StateReleasing {
		t.Fatalf("record state = %s, want RELEASING", repository.record.State)
	}
}

func TestRuntimeCleanupCoordinatorRevokesBindingAfterEmptyContainment(t *testing.T) {
	record := cleanupRecord()
	supervisor := &cleanupSupervisor{owned: true}
	coordinator, repository, _, _, transport, peer := newCleanupCoordinator(t, record, supervisor)
	defer peer.Close()
	revoker := &cleanupBindingRevoker{}
	publisher := &cleanupBindingPublisher{}
	if err := coordinator.SetContainmentBindingRevoker(revoker); err != nil {
		t.Fatal(err)
	}
	if err := coordinator.SetBindingStatePublisher(publisher); err != nil {
		t.Fatal(err)
	}

	changed, err := coordinator.DisconnectAndCleanup(context.Background(), record.Identity,
		record.AttachmentGeneration, transport, &runtimeprocess.Process{})
	if err != nil || !changed {
		t.Fatalf("DisconnectAndCleanup() = (%v, %v), want (true, nil)", changed, err)
	}
	if revoker.calls != 1 || publisher.calls != 1 || repository.record.State != runtimeattachment.StateReleased {
		t.Fatalf("binding revocations/publications = %d/%d, state = %s; want one each and RELEASED",
			revoker.calls, publisher.calls, repository.record.State)
	}
}


func TestRuntimeCleanupCoordinatorKeepsReleasingWhenBrokerStatePublicationFails(t *testing.T) {
	record := cleanupRecord()
	supervisor := &cleanupSupervisor{owned: true}
	coordinator, repository, _, _, transport, peer := newCleanupCoordinator(t, record, supervisor)
	defer peer.Close()
	revoker := &cleanupBindingRevoker{}
	publisher := &cleanupBindingPublisher{err: errors.New("broker state publication failed")}
	if err := coordinator.SetContainmentBindingRevoker(revoker); err != nil {
		t.Fatal(err)
	}
	if err := coordinator.SetBindingStatePublisher(publisher); err != nil {
		t.Fatal(err)
	}

	changed, err := coordinator.DisconnectAndCleanup(context.Background(), record.Identity,
		record.AttachmentGeneration, transport, &runtimeprocess.Process{})
	if err == nil || changed {
		t.Fatalf("DisconnectAndCleanup() = (%v, %v), want publication failure", changed, err)
	}
	if revoker.calls != 1 || publisher.calls != 1 ||
		repository.record.State != runtimeattachment.StateReleasing || supervisor.forgets != 0 {
		t.Fatalf("revoker/publisher/state/forget = %d/%d/%s/%d; want 1/1/RELEASING/0",
			revoker.calls, publisher.calls, repository.record.State, supervisor.forgets)
	}
}

func TestRuntimeCleanupCoordinatorDoesNotRevokeBindingWhenContainmentIsNotEmpty(t *testing.T) {
	record := cleanupRecord()
	supervisor := &cleanupSupervisor{owned: true}
	coordinator, repository, _, _, transport, peer := newCleanupCoordinator(t, record, supervisor)
	defer peer.Close()
	snapshot := emptyCleanupContainment()
	snapshot.RuntimeBoundary = runtimeattachment.ContainmentPopulated
	coordinator.containment = &cleanupContainmentPort{snapshot: snapshot}
	revoker := &cleanupBindingRevoker{}
	if err := coordinator.SetContainmentBindingRevoker(revoker); err != nil {
		t.Fatal(err)
	}

	changed, err := coordinator.DisconnectAndCleanup(context.Background(), record.Identity,
		record.AttachmentGeneration, transport, &runtimeprocess.Process{})
	if !errors.Is(err, runtimeattachment.ErrContainmentEvidenceRequired) || changed {
		t.Fatalf("DisconnectAndCleanup() = (%v, %v), want (false, containment evidence required)", changed, err)
	}
	if revoker.calls != 0 || supervisor.forgets != 0 || repository.record.State != runtimeattachment.StateReleasing {
		t.Fatal("binding revocation or supervisor release occurred without empty-containment evidence")
	}
}

func TestRuntimeCleanupCoordinatorRetainsOwnershipWhenBindingRevocationFails(t *testing.T) {
	record := cleanupRecord()
	supervisor := &cleanupSupervisor{owned: true}
	coordinator, repository, _, _, transport, peer := newCleanupCoordinator(t, record, supervisor)
	defer peer.Close()
	revoker := &cleanupBindingRevoker{err: errors.New("binding store unavailable")}
	if err := coordinator.SetContainmentBindingRevoker(revoker); err != nil {
		t.Fatal(err)
	}

	changed, err := coordinator.DisconnectAndCleanup(context.Background(), record.Identity,
		record.AttachmentGeneration, transport, &runtimeprocess.Process{})
	if err == nil || changed {
		t.Fatalf("DisconnectAndCleanup() = (%v, %v), want (false, error)", changed, err)
	}
	if revoker.calls != 1 || supervisor.forgets != 0 || repository.record.State != runtimeattachment.StateReleasing {
		t.Fatal("binding revocation failure must preserve RELEASING state and supervisor ownership")
	}
}
