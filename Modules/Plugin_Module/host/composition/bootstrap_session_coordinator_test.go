package composition

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"pride-plugin-module/bootstrapprotocol"
	"pride-plugin-module/host/bootstraptransport"
	"pride-plugin-module/host/runtimeattachment"
)

type coordinatorRepository struct {
	record runtimeattachment.Record
	casErr error
}

func (r *coordinatorRepository) Create(context.Context, runtimeattachment.Record) error {
	return errors.New("not implemented")
}
func (r *coordinatorRepository) Get(context.Context, string) (runtimeattachment.Record, error) {
	return r.record, nil
}
func (r *coordinatorRepository) ListActive(context.Context, int) ([]runtimeattachment.Record, error) {
	return nil, nil
}
func (r *coordinatorRepository) CompareAndSwap(_ context.Context, next runtimeattachment.Record, expectedRevision int64) error {
	if r.casErr != nil {
		return r.casErr
	}
	if expectedRevision != r.record.Revision {
		return runtimeattachment.ErrConflict
	}
	if next.Revision != expectedRevision+1 || next.Identity != r.record.Identity ||
		next.AttachmentGeneration != r.record.AttachmentGeneration ||
		next.State != runtimeattachment.StateUnknown {
		return runtimeattachment.ErrInvalidTransition
	}
	r.record = next
	return nil
}

func authenticatedAttachment() runtimeattachment.Record {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	return runtimeattachment.Record{
		Identity: runtimeattachment.RuntimeIdentity{
			InstanceID: "runtime-1", PluginID: "org.example.test",
			PluginVersion: "1.0.0", ArtifactSHA256: strings.Repeat("a", 64),
		},
		State: runtimeattachment.StateAuthenticated, AttachmentGeneration: 4, Revision: 7,
		Platform: "linux", HostSessionID: "host-session",
		Process: runtimeattachment.ProcessLocator{
			PID: 1234, ProcessGeneration: "start-1234",
			OSIdentity: "uid:1000", ExecutableIdentity: "sha256:bootstrap",
		},
		WorkspaceLocator: "/runtime/runtime-1", EndpointLocator: "/runtime/runtime-1/control.sock",
		LaunchOperationID: "operation-1", CreatedAt: now, UpdatedAt: now,
	}
}

func coordinatorConnection(t *testing.T) (*AuthenticatedBootstrapConnection, *bootstrapprotocol.Session, net.Conn) {
	t.Helper()
	stream, peer := net.Pipe()
	session := &bootstrapprotocol.Session{}
	sessionConn, err := bootstrapprotocol.NewSessionConn(stream, session)
	if err != nil {
		t.Fatal(err)
	}
	return &AuthenticatedBootstrapConnection{
		identity:             authenticatedAttachment().Identity,
		attachmentGeneration: authenticatedAttachment().AttachmentGeneration,
		connection: &bootstraptransport.Connection{
			SessionConn: sessionConn,
			Dispatcher:  &bootstrapprotocol.Dispatcher{},
		},
	}, session, peer
}

func TestBootstrapSessionCoordinatorPersistsUnknownOnCurrentDisconnect(t *testing.T) {
	repository := &coordinatorRepository{record: authenticatedAttachment()}
	coordinator, err := NewBootstrapSessionCoordinator(repository)
	if err != nil {
		t.Fatal(err)
	}
	connection, session, peer := coordinatorConnection(t)
	defer peer.Close()

	record := repository.record
	transport := connection.connection
	if err := coordinator.Adopt(context.Background(), connection); err != nil {
		t.Fatalf("Adopt() error = %v", err)
	}
	if err := coordinator.Adopt(context.Background(), connection); !errors.Is(err, ErrInvalidBootstrapConnection) {
		t.Fatalf("second Adopt() error = %v, want ErrInvalidBootstrapConnection", err)
	}
	changed, err := coordinator.Disconnect(context.Background(), record.Identity, record.AttachmentGeneration, transport)
	if err != nil {
		t.Fatalf("Disconnect() error = %v", err)
	}
	if !changed {
		t.Fatal("Disconnect() did not process current session")
	}
	if repository.record.State != runtimeattachment.StateUnknown || repository.record.Revision != record.Revision+1 {
		t.Fatalf("persisted record = state %s revision %d, want UNKNOWN revision %d",
			repository.record.State, repository.record.Revision, record.Revision+1)
	}
	if !session.Failed() {
		t.Fatal("disconnected session was not closed")
	}
	if _, ok := coordinator.Get(record.Identity, record.AttachmentGeneration); ok {
		t.Fatal("disconnected session remains owned")
	}
}

func TestBootstrapSessionCoordinatorStaleSameGenerationDisconnectIsNoop(t *testing.T) {
	repository := &coordinatorRepository{record: authenticatedAttachment()}
	coordinator, err := NewBootstrapSessionCoordinator(repository)
	if err != nil {
		t.Fatal(err)
	}
	record := repository.record
	old, oldSession, oldPeer := coordinatorConnection(t)
	oldTransport := old.connection
	defer oldPeer.Close()
	replacement, _, replacementPeer := coordinatorConnection(t)
	replacementTransport := replacement.connection
	defer replacementPeer.Close()

	if err := coordinator.Adopt(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	if err := coordinator.Adopt(context.Background(), replacement); err != nil {
		t.Fatal(err)
	}
	changed, err := coordinator.Disconnect(context.Background(), record.Identity, record.AttachmentGeneration, oldTransport)
	if err != nil {
		t.Fatalf("stale Disconnect() error = %v", err)
	}
	if changed {
		t.Fatal("stale disconnect was processed")
	}
	if repository.record.State != runtimeattachment.StateAuthenticated || repository.record.Revision != record.Revision {
		t.Fatal("stale disconnect changed durable attachment")
	}
	if !oldSession.Failed() {
		t.Fatal("replaced old session was not closed")
	}
	got, ok := coordinator.Get(record.Identity, record.AttachmentGeneration)
	if !ok || got != replacementTransport {
		t.Fatal("stale disconnect removed replacement session")
	}
}

func TestBootstrapSessionCoordinatorRejectsMismatchedOrUnauthenticatedAttachment(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*runtimeattachment.Record)
		want   error
	}{
		{"identity", func(r *runtimeattachment.Record) { r.Identity.InstanceID = "other" }, ErrAttachmentIdentityMismatch},
		{"generation", func(r *runtimeattachment.Record) { r.AttachmentGeneration++ }, ErrAttachmentGenerationMismatch},
		{"state", func(r *runtimeattachment.Record) { r.State = runtimeattachment.StateSpawned }, ErrAttachmentNotAuthenticated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			record := authenticatedAttachment()
			repository := &coordinatorRepository{record: record}
			coordinator, err := NewBootstrapSessionCoordinator(repository)
			if err != nil {
				t.Fatal(err)
			}
			connection, session, peer := coordinatorConnection(t)
			defer peer.Close()
			tt.mutate(&repository.record)
			err = coordinator.Adopt(context.Background(), connection)
			if !errors.Is(err, tt.want) {
				t.Fatalf("Adopt() error = %v, want %v", err, tt.want)
			}
			if !session.Failed() {
				t.Fatal("rejected connection was not closed")
			}
			if coordinator.owner.Len() != 0 {
				t.Fatal("rejected connection was adopted")
			}
		})
	}
}

func TestBootstrapSessionCoordinatorCASFailureRetainsOwnedConnection(t *testing.T) {
	repository := &coordinatorRepository{record: authenticatedAttachment(), casErr: runtimeattachment.ErrConflict}
	coordinator, err := NewBootstrapSessionCoordinator(repository)
	if err != nil {
		t.Fatal(err)
	}
	record := repository.record
	connection, session, peer := coordinatorConnection(t)
	defer peer.Close()
	transport := connection.connection
	if err := coordinator.Adopt(context.Background(), connection); err != nil {
		t.Fatal(err)
	}

	changed, err := coordinator.Disconnect(context.Background(), record.Identity, record.AttachmentGeneration, transport)
	if !errors.Is(err, runtimeattachment.ErrConflict) || changed {
		t.Fatalf("Disconnect() = (%v, %v), want (false, ErrConflict)", changed, err)
	}
	got, ok := coordinator.Get(record.Identity, record.AttachmentGeneration)
	if !ok || got != transport || session.Failed() {
		t.Fatal("CAS failure unexpectedly relinquished or closed owned connection")
	}
	if repository.record.State != runtimeattachment.StateAuthenticated {
		t.Fatal("CAS failure changed durable attachment")
	}
}

func TestBootstrapSessionCoordinatorRejectsCanceledContext(t *testing.T) {
	repository := &coordinatorRepository{record: authenticatedAttachment()}
	coordinator, err := NewBootstrapSessionCoordinator(repository)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	connection, session, peer := coordinatorConnection(t)
	defer peer.Close()
	err = coordinator.Adopt(ctx, connection)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Adopt() error = %v, want context.Canceled", err)
	}
	if !session.Failed() {
		t.Fatal("connection was not closed after canceled adoption")
	}
	if repository.record.State != runtimeattachment.StateUnknown ||
		repository.record.Revision != authenticatedAttachment().Revision+1 {
		t.Fatalf("failed adoption record = state %s revision %d, want UNKNOWN revision %d",
			repository.record.State, repository.record.Revision, authenticatedAttachment().Revision+1)
	}
}

func TestBootstrapSessionCoordinatorCanceledReplacementPreservesOwnedSession(t *testing.T) {
	repository := &coordinatorRepository{record: authenticatedAttachment()}
	coordinator, err := NewBootstrapSessionCoordinator(repository)
	if err != nil {
		t.Fatal(err)
	}
	record := repository.record
	current, currentSession, currentPeer := coordinatorConnection(t)
	defer currentPeer.Close()
	currentTransport := current.connection
	if err := coordinator.Adopt(context.Background(), current); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	replacement, replacementSession, replacementPeer := coordinatorConnection(t)
	defer replacementPeer.Close()
	if err := coordinator.Adopt(ctx, replacement); !errors.Is(err, context.Canceled) {
		t.Fatalf("replacement Adopt() error = %v, want context.Canceled", err)
	}

	got, ok := coordinator.Get(record.Identity, record.AttachmentGeneration)
	if !ok || got != currentTransport {
		t.Fatal("failed replacement removed the existing owned session")
	}
	if currentSession.Failed() || !replacementSession.Failed() {
		t.Fatal("failed replacement changed the wrong session lifecycle")
	}
	if repository.record.State != runtimeattachment.StateAuthenticated ||
		repository.record.Revision != record.Revision {
		t.Fatal("failed replacement changed the durable state of the existing session")
	}
}

func TestBootstrapSessionCoordinatorReturnsReconciliationFailure(t *testing.T) {
	repository := &coordinatorRepository{
		record: authenticatedAttachment(),
		casErr: runtimeattachment.ErrConflict,
	}
	coordinator, err := NewBootstrapSessionCoordinator(repository)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	connection, session, peer := coordinatorConnection(t)
	defer peer.Close()

	err = coordinator.Adopt(ctx, connection)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, runtimeattachment.ErrConflict) {
		t.Fatalf("Adopt() error = %v, want context.Canceled and ErrConflict", err)
	}
	if !session.Failed() {
		t.Fatal("connection was not closed after failed reconciliation")
	}
	if repository.record.State != runtimeattachment.StateAuthenticated {
		t.Fatal("failed reconciliation changed durable attachment")
	}
}
