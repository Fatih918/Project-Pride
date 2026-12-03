package composition

import (
	"net"
	"strings"
	"testing"

	"pride-plugin-module/bootstrapprotocol"
	"pride-plugin-module/host/bootstraptransport"
	"pride-plugin-module/host/runtimeattachment"
)

func testRuntimeIdentity() runtimeattachment.RuntimeIdentity {
	return runtimeattachment.RuntimeIdentity{
		InstanceID:     "runtime-1",
		PluginID:       "org.example.test",
		PluginVersion:  "1.0.0",
		ArtifactSHA256: strings.Repeat("a", 64),
	}
}

func testBootstrapConnection(t *testing.T) (*bootstraptransport.Connection, *bootstrapprotocol.Session, net.Conn) {
	t.Helper()
	stream, peer := net.Pipe()
	session := &bootstrapprotocol.Session{}
	sessionConn, err := bootstrapprotocol.NewSessionConn(stream, session)
	if err != nil {
		t.Fatalf("NewSessionConn() error = %v", err)
	}
	return &bootstraptransport.Connection{
		SessionConn: sessionConn,
		Dispatcher:  &bootstrapprotocol.Dispatcher{},
	}, session, peer
}

func TestBootstrapConnectionOwnerAdoptsExactGeneration(t *testing.T) {
	owner := NewBootstrapConnectionOwner()
	identity := testRuntimeIdentity()
	connection, _, peer := testBootstrapConnection(t)
	defer peer.Close()

	if err := owner.Adopt(identity, 4, connection); err != nil {
		t.Fatalf("Adopt() error = %v", err)
	}
	got, ok := owner.Get(identity, 4)
	if !ok || got != connection {
		t.Fatalf("Get() = (%p, %v), want (%p, true)", got, ok, connection)
	}
	if _, ok := owner.Get(identity, 3); ok {
		t.Fatal("Get() accepted stale attachment generation")
	}
	if owner.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", owner.Len())
	}
}

func TestBootstrapConnectionOwnerRejectsAndClosesStaleGeneration(t *testing.T) {
	owner := NewBootstrapConnectionOwner()
	identity := testRuntimeIdentity()
	current, _, currentPeer := testBootstrapConnection(t)
	defer currentPeer.Close()
	if err := owner.Adopt(identity, 5, current); err != nil {
		t.Fatal(err)
	}

	stale, staleSession, stalePeer := testBootstrapConnection(t)
	defer stalePeer.Close()
	if err := owner.Adopt(identity, 4, stale); err != ErrStaleAttachmentGeneration {
		t.Fatalf("Adopt(stale) error = %v, want ErrStaleAttachmentGeneration", err)
	}
	if !staleSession.Failed() {
		t.Fatal("rejected stale connection was not closed")
	}
	got, ok := owner.Get(identity, 5)
	if !ok || got != current {
		t.Fatal("stale connection replaced the current generation")
	}
}

func TestBootstrapConnectionOwnerReplacesAndClosesPreviousSession(t *testing.T) {
	owner := NewBootstrapConnectionOwner()
	identity := testRuntimeIdentity()
	previous, previousSession, previousPeer := testBootstrapConnection(t)
	defer previousPeer.Close()
	next, _, nextPeer := testBootstrapConnection(t)
	defer nextPeer.Close()

	if err := owner.Adopt(identity, 7, previous); err != nil {
		t.Fatal(err)
	}
	if err := owner.Adopt(identity, 7, next); err != nil {
		t.Fatal(err)
	}
	if !previousSession.Failed() {
		t.Fatal("replaced session was not closed")
	}
	got, ok := owner.Get(identity, 7)
	if !ok || got != next {
		t.Fatal("replacement session was not retained")
	}
}

func TestBootstrapConnectionOwnerRemoveRequiresCurrentGeneration(t *testing.T) {
	owner := NewBootstrapConnectionOwner()
	identity := testRuntimeIdentity()
	connection, session, peer := testBootstrapConnection(t)
	defer peer.Close()
	if err := owner.Adopt(identity, 8, connection); err != nil {
		t.Fatal(err)
	}

	if owner.Remove(identity, 7) {
		t.Fatal("Remove() removed a different generation")
	}
	if session.Failed() {
		t.Fatal("stale Remove() closed the current session")
	}
	if !owner.Remove(identity, 8) {
		t.Fatal("Remove() did not remove the current generation")
	}
	if !session.Failed() {
		t.Fatal("Remove() did not close the owned session")
	}
	if owner.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", owner.Len())
	}
}

func TestBootstrapConnectionOwnerCloseAllIsTerminalAndIdempotent(t *testing.T) {
	owner := NewBootstrapConnectionOwner()
	identity := testRuntimeIdentity()
	connection, session, peer := testBootstrapConnection(t)
	defer peer.Close()
	if err := owner.Adopt(identity, 9, connection); err != nil {
		t.Fatal(err)
	}

	owner.CloseAll()
	owner.CloseAll()
	if !session.Failed() {
		t.Fatal("CloseAll() did not close the owned session")
	}
	if owner.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", owner.Len())
	}

	next, nextSession, nextPeer := testBootstrapConnection(t)
	defer nextPeer.Close()
	if err := owner.Adopt(identity, 10, next); err != ErrConnectionOwnerClosed {
		t.Fatalf("Adopt() after CloseAll() error = %v, want ErrConnectionOwnerClosed", err)
	}
	if !nextSession.Failed() {
		t.Fatal("connection rejected by closed owner was not closed")
	}
}

func TestBootstrapConnectionOwnerRejectsInvalidConnection(t *testing.T) {
	owner := NewBootstrapConnectionOwner()
	if err := owner.Adopt(testRuntimeIdentity(), 1, nil); err != ErrInvalidBootstrapConnection {
		t.Fatalf("Adopt(nil) error = %v, want ErrInvalidBootstrapConnection", err)
	}
	if err := owner.Adopt(testRuntimeIdentity(), 0, &bootstraptransport.Connection{}); err != ErrInvalidBootstrapConnection {
		t.Fatalf("Adopt(invalid generation) error = %v, want ErrInvalidBootstrapConnection", err)
	}
}

func TestBootstrapConnectionOwnerStaleSameGenerationDisconnectCannotRemoveReplacement(t *testing.T) {
	owner := NewBootstrapConnectionOwner()
	identity := testRuntimeIdentity()
	previous, previousSession, previousPeer := testBootstrapConnection(t)
	defer previousPeer.Close()
	replacement, _, replacementPeer := testBootstrapConnection(t)
	defer replacementPeer.Close()

	if err := owner.Adopt(identity, 11, previous); err != nil {
		t.Fatal(err)
	}
	if err := owner.Adopt(identity, 11, replacement); err != nil {
		t.Fatal(err)
	}
	if owner.RemoveConnection(identity, 11, previous) {
		t.Fatal("stale disconnect removed the same-generation replacement")
	}
	if previousSession.Failed() == false {
		t.Fatal("replaced session was not closed")
	}
	got, ok := owner.Get(identity, 11)
	if !ok || got != replacement {
		t.Fatal("stale disconnect removed or changed the replacement session")
	}
	if !owner.RemoveConnection(identity, 11, replacement) {
		t.Fatal("current disconnect did not remove the exact session")
	}
}
