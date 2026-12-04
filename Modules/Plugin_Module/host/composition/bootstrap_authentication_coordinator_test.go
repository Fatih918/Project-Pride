package composition

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pride-plugin-module/bootstrapprotocol"
	"pride-plugin-module/host/bootstraptransport"
	"pride-plugin-module/host/runtimeattachment"
)

type authenticationRepository struct {
	record runtimeattachment.Record
	casErr error
}

func (r *authenticationRepository) Create(context.Context, runtimeattachment.Record) error {
	return errors.New("not implemented")
}
func (r *authenticationRepository) Get(_ context.Context, id string) (runtimeattachment.Record, error) {
	if id != r.record.Identity.InstanceID {
		return runtimeattachment.Record{}, runtimeattachment.ErrNotFound
	}
	return r.record, nil
}
func (r *authenticationRepository) ListActive(context.Context, int) ([]runtimeattachment.Record, error) {
	return nil, nil
}
func (r *authenticationRepository) CompareAndSwap(_ context.Context, next runtimeattachment.Record, expected int64) error {
	if r.casErr != nil {
		return r.casErr
	}
	if expected != r.record.Revision {
		return runtimeattachment.ErrConflict
	}
	if next.Revision != expected+1 || next.Identity != r.record.Identity ||
		next.AttachmentGeneration != r.record.AttachmentGeneration ||
		next.State != runtimeattachment.StateAuthenticated {
		return runtimeattachment.ErrInvalidTransition
	}
	r.record = next
	return nil
}

type authenticationPeer struct{ called atomic.Bool }

func (a *authenticationPeer) Authenticate(_ context.Context, _ net.Conn, process runtimeattachment.ProcessLocator) error {
	a.called.Store(true)
	return process.Validate(true)
}

func authenticationRecord() runtimeattachment.Record {
	now := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)
	return runtimeattachment.Record{
		Identity: runtimeattachment.RuntimeIdentity{
			InstanceID: "runtime-auth-1", PluginID: "example.plugin",
			PluginVersion: "1.0.0", ArtifactSHA256: strings.Repeat("a", 64),
		},
		State: runtimeattachment.StateSpawned, AttachmentGeneration: 3, Revision: 5,
		Platform: "linux", HostSessionID: "host-session-auth",
		Process: runtimeattachment.ProcessLocator{
			PID: 42, ProcessGeneration: "generation-42",
			OSIdentity: "user-1", ExecutableIdentity: "file-identity-42",
		},
		WorkspaceLocator:  "/runtime/runtime-auth-1",
		EndpointLocator:   "/runtime/runtime-auth-1/bootstrap.sock",
		LaunchOperationID: "launch-auth-1", CreatedAt: now, UpdatedAt: now,
	}
}

func authenticationEvidence(record runtimeattachment.Record) bootstrapprotocol.HandshakeEvidence {
	return bootstrapprotocol.HandshakeEvidence{
		RuntimeIdentity: bootstrapprotocol.RuntimeIdentity{
			PluginID:       record.Identity.PluginID,
			PluginVersion:  record.Identity.PluginVersion,
			InstanceID:     record.Identity.InstanceID,
			ArtifactSHA256: record.Identity.ArtifactSHA256,
		},
		AttachmentGeneration:       uint64(record.AttachmentGeneration),
		ConfigurationSchemaVersion: "1.0.0",
		ConfigurationDigest:        strings.Repeat("b", 64),
		BootstrapVersion:           "1.0.0",
		BootstrapSHA256:            strings.Repeat("c", 64),
	}
}

func completeBootstrapHandshake(t *testing.T, stream net.Conn, evidence bootstrapprotocol.HandshakeEvidence) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		defer stream.Close()
		hello, err := bootstrapprotocol.ReadMessage(stream)
		if err != nil {
			done <- err
			return
		}
		handshake, err := bootstrapprotocol.NewBootstrapHandshake(evidence, bootstrapprotocol.StateDormant, false)
		if err != nil {
			done <- err
			return
		}
		response, err := handshake.AcceptHostHello(hello, "bootstrap-hello-1")
		if err == nil {
			err = bootstrapprotocol.WriteMessage(stream, response)
		}
		if err != nil {
			done <- err
			return
		}
		binding, err := bootstrapprotocol.ReadMessage(stream)
		if err == nil {
			var status bootstrapprotocol.Envelope
			status, err = handshake.AcceptSessionBinding(binding, "bootstrap-status-2")
			if err == nil {
				err = bootstrapprotocol.WriteMessage(stream, status)
			}
		}
		if err == nil {
			_, err = handshake.NewSession()
		}
		done <- err
	}()
	return done
}

func TestEstablishAuthenticatedBootstrapConnectionPersistsStateAfterHandshake(t *testing.T) {
	record := authenticationRecord()
	repository := &authenticationRepository{record: record}
	host, peer := net.Pipe()
	evidence := authenticationEvidence(record)
	peerDone := completeBootstrapHandshake(t, peer, evidence)
	authenticator := &authenticationPeer{}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	connection, err := EstablishAuthenticatedBootstrapConnection(
		ctx, repository, host, record.Identity, record.AttachmentGeneration, evidence, authenticator,
	)
	if err != nil {
		t.Fatalf("EstablishAuthenticatedBootstrapConnection() error = %v", err)
	}
	defer connection.Close()

	if err := <-peerDone; err != nil {
		t.Fatalf("Bootstrap handshake failed: %v", err)
	}
	if !authenticator.called.Load() {
		t.Fatal("OS peer authentication was not performed")
	}
	if repository.record.State != runtimeattachment.StateAuthenticated ||
		repository.record.Revision != record.Revision+1 ||
		repository.record.Process != record.Process {
		t.Fatalf("persisted attachment = %#v; want authenticated revision with unchanged process identity", repository.record)
	}
}

func TestEstablishAuthenticatedBootstrapConnectionRejectsMismatchedEvidence(t *testing.T) {
	record := authenticationRecord()
	repository := &authenticationRepository{record: record}
	host, peer := net.Pipe()
	defer peer.Close()
	evidence := authenticationEvidence(record)
	evidence.AttachmentGeneration++

	connection, err := EstablishAuthenticatedBootstrapConnection(
		context.Background(), repository, host, record.Identity, record.AttachmentGeneration,
		evidence, &authenticationPeer{},
	)
	if connection != nil || !errors.Is(err, ErrBootstrapEvidenceMismatch) {
		t.Fatalf("result = (%v, %v), want nil and ErrBootstrapEvidenceMismatch", connection, err)
	}
	if repository.record.State != runtimeattachment.StateSpawned || repository.record.Revision != record.Revision {
		t.Fatal("mismatched evidence changed durable attachment")
	}
}

func TestEstablishAuthenticatedBootstrapConnectionCASFailureClosesSession(t *testing.T) {
	record := authenticationRecord()
	repository := &authenticationRepository{record: record, casErr: runtimeattachment.ErrConflict}
	host, peer := net.Pipe()
	peerDone := completeBootstrapHandshake(t, peer, authenticationEvidence(record))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	connection, err := EstablishAuthenticatedBootstrapConnection(
		ctx, repository, host, record.Identity, record.AttachmentGeneration,
		authenticationEvidence(record), &authenticationPeer{},
	)
	if connection != nil || !errors.Is(err, runtimeattachment.ErrConflict) {
		t.Fatalf("result = (%v, %v), want nil and ErrConflict", connection, err)
	}
	if err := <-peerDone; err != nil {
		t.Fatalf("Bootstrap handshake failed: %v", err)
	}
	if repository.record.State != runtimeattachment.StateSpawned || repository.record.Revision != record.Revision {
		t.Fatal("CAS failure changed durable attachment")
	}
}
