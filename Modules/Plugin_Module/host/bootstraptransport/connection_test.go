package bootstraptransport

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"pride-plugin-module/bootstrapprotocol"
	"pride-plugin-module/host/runtimeattachment"
)

type testPeerAuthenticator struct {
	called atomic.Bool
	err    error
}

func (a *testPeerAuthenticator) Authenticate(_ context.Context, _ net.Conn, expected runtimeattachment.ProcessLocator) error {
	a.called.Store(true)
	if expected.Validate(true) != nil {
		return runtimeattachment.ErrInvalidRecord
	}
	return a.err
}

func testEvidence() bootstrapprotocol.HandshakeEvidence {
	return bootstrapprotocol.HandshakeEvidence{
		RuntimeIdentity: bootstrapprotocol.RuntimeIdentity{
			PluginID:       "example.plugin",
			PluginVersion:  "1.0.0",
			InstanceID:     "runtime-1",
			ArtifactSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
		AttachmentGeneration:       3,
		ConfigurationSchemaVersion: "1.0.0",
		ConfigurationDigest:        "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		BootstrapVersion:           "1.0.0",
		BootstrapSHA256:            "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
	}
}

func testProcessLocator() runtimeattachment.ProcessLocator {
	return runtimeattachment.ProcessLocator{
		PID: 42, ProcessGeneration: "generation-42",
		OSIdentity: "user-1", ExecutableIdentity: "file-identity-42",
	}
}

func TestEstablishHostConnectionAuthenticatesAndBindsSession(t *testing.T) {
	hostStream, bootstrapStream := net.Pipe()
	authenticator := &testPeerAuthenticator{}
	evidence := testEvidence()
	bootstrapDone := make(chan error, 1)
	releaseBootstrap := make(chan struct{})

	go func() {
		defer bootstrapStream.Close()
		hello, err := bootstrapprotocol.ReadMessage(bootstrapStream)
		if err != nil {
			bootstrapDone <- err
			return
		}
		bootstrapHandshake, err := bootstrapprotocol.NewBootstrapHandshake(evidence, bootstrapprotocol.StateDormant, false)
		if err != nil {
			bootstrapDone <- err
			return
		}
		response, err := bootstrapHandshake.AcceptHostHello(hello, "bootstrap-hello-1")
		if err != nil {
			bootstrapDone <- err
			return
		}
		if err := bootstrapprotocol.WriteMessage(bootstrapStream, response); err != nil {
			bootstrapDone <- err
			return
		}
		binding, err := bootstrapprotocol.ReadMessage(bootstrapStream)
		if err != nil {
			bootstrapDone <- err
			return
		}
		status, err := bootstrapHandshake.AcceptSessionBinding(binding, "bootstrap-status-2")
		if err != nil {
			bootstrapDone <- err
			return
		}
		if err := bootstrapprotocol.WriteMessage(bootstrapStream, status); err != nil {
			bootstrapDone <- err
			return
		}
		_, err = bootstrapHandshake.NewSession()
		bootstrapDone <- err
		if err == nil {
			<-releaseBootstrap
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	connection, err := EstablishHostConnection(ctx, hostStream, testProcessLocator(), evidence, authenticator)
	if err != nil {
		t.Fatalf("EstablishHostConnection() error = %v", err)
	}
	defer connection.Close()

	if !authenticator.called.Load() {
		t.Fatal("OS peer authenticator was not called")
	}
	if connection.SessionConn == nil || connection.Dispatcher == nil {
		t.Fatal("established connection is missing session transport or dispatcher")
	}
	if got := connection.Dispatcher.State(); got != bootstrapprotocol.StateDormant {
		t.Fatalf("dispatcher state = %q, want dormant", got)
	}
	if err := <-bootstrapDone; err != nil {
		t.Fatalf("Bootstrap handshake failed: %v", err)
	}
	close(releaseBootstrap)
}

func TestEstablishHostConnectionRejectsPeerBeforeProtocolExchange(t *testing.T) {
	hostStream, bootstrapStream := net.Pipe()
	defer bootstrapStream.Close()
	authFailure := errors.New("peer PID mismatch")
	authenticator := &testPeerAuthenticator{err: authFailure}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	connection, err := EstablishHostConnection(ctx, hostStream, testProcessLocator(), testEvidence(), authenticator)
	if connection != nil {
		t.Fatal("connection must be nil when peer authentication fails")
	}
	if !errors.Is(err, ErrPeerAuthentication) {
		t.Fatalf("error = %v, want ErrPeerAuthentication", err)
	}
	if !authenticator.called.Load() {
		t.Fatal("OS peer authenticator was not called")
	}

	_ = bootstrapStream.SetReadDeadline(time.Now().Add(25 * time.Millisecond))
	if _, readErr := bootstrapprotocol.ReadMessage(bootstrapStream); readErr == nil {
		t.Fatal("protocol bytes were exchanged before peer authentication succeeded")
	}
}

func TestEstablishHostConnectionClosesOnMalformedBootstrapHello(t *testing.T) {
	hostStream, bootstrapStream := net.Pipe()
	authenticator := &testPeerAuthenticator{}
	bootstrapDone := make(chan error, 1)

	go func() {
		defer bootstrapStream.Close()
		if _, err := bootstrapprotocol.ReadMessage(bootstrapStream); err != nil {
			bootstrapDone <- err
			return
		}
		bootstrapDone <- bootstrapprotocol.WriteFrame(bootstrapStream, []byte("{"))
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	connection, err := EstablishHostConnection(ctx, hostStream, testProcessLocator(), testEvidence(), authenticator)
	if err == nil || connection != nil {
		t.Fatalf("EstablishHostConnection() = (%v, %v), want handshake failure", connection, err)
	}
	if !errors.Is(err, ErrHandshake) {
		t.Fatalf("error = %v, want ErrHandshake", err)
	}
	if writeErr := <-bootstrapDone; writeErr != nil {
		t.Fatalf("write malformed frame: %v", writeErr)
	}
}

func TestEstablishHostConnectionClosesOnBootstrapDisconnect(t *testing.T) {
	hostStream, bootstrapStream := net.Pipe()
	authenticator := &testPeerAuthenticator{}
	bootstrapClosed := make(chan struct{})

	go func() {
		defer close(bootstrapClosed)
		defer bootstrapStream.Close()
		_, _ = bootstrapprotocol.ReadMessage(bootstrapStream)
		// Closing after the first Host hello simulates Bootstrap exiting before
		// it can complete the session-binding exchange.
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	connection, err := EstablishHostConnection(ctx, hostStream, testProcessLocator(), testEvidence(), authenticator)
	if err == nil || connection != nil {
		t.Fatalf("EstablishHostConnection() = (%v, %v), want disconnect failure", connection, err)
	}
	if !errors.Is(err, ErrHandshake) {
		t.Fatalf("error = %v, want ErrHandshake", err)
	}
	select {
	case <-bootstrapClosed:
	case <-time.After(time.Second):
		t.Fatal("Bootstrap peer did not close")
	}
}

func TestEstablishHostConnectionHonorsHandshakeDeadline(t *testing.T) {
	hostStream, bootstrapStream := net.Pipe()
	authenticator := &testPeerAuthenticator{}
	bootstrapRead := make(chan error, 1)

	go func() {
		defer bootstrapStream.Close()
		if _, err := bootstrapprotocol.ReadMessage(bootstrapStream); err != nil {
			bootstrapRead <- err
			return
		}
		_, err := bootstrapprotocol.ReadMessage(bootstrapStream)
		bootstrapRead <- err
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	connection, err := EstablishHostConnection(ctx, hostStream, testProcessLocator(), testEvidence(), authenticator)
	if err == nil || connection != nil {
		t.Fatalf("EstablishHostConnection() = (%v, %v), want deadline failure", connection, err)
	}
	if !errors.Is(err, ErrHandshake) && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want handshake deadline failure", err)
	}
	if readErr := <-bootstrapRead; readErr == nil {
		t.Fatal("Bootstrap stream remained open after handshake deadline")
	}
}
