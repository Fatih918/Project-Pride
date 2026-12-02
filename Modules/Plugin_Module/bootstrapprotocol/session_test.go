package bootstrapprotocol

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

func establishedSessionPair(t *testing.T) (*Session, *Session, HandshakeEvidence, string) {
	t.Helper()
	evidence := handshakeTestEvidence()
	challenge := strings.Repeat("c", 64)
	sessionID := strings.Repeat("a", 64)
	host, err := NewHostHandshake(evidence, challenge, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := NewBootstrapHandshake(evidence, StateDormant, false)
	if err != nil {
		t.Fatal(err)
	}
	hostHello, err := host.Start("host-hello")
	if err != nil {
		t.Fatal(err)
	}
	bootstrapHello, err := bootstrap.AcceptHostHello(hostHello, "bootstrap-hello")
	if err != nil {
		t.Fatal(err)
	}
	statusRequest, err := host.AcceptBootstrapHello(bootstrapHello, "status-request")
	if err != nil {
		t.Fatal(err)
	}
	statusResponse, err := bootstrap.AcceptSessionBinding(statusRequest, "status-response")
	if err != nil {
		t.Fatal(err)
	}
	if err := host.AcceptStatusResponse(statusResponse); err != nil {
		t.Fatal(err)
	}
	hostSession, err := host.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	bootstrapSession, err := bootstrap.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.NewSession(); !errors.Is(err, ErrHandshakeState) {
		t.Fatalf("second Host NewSession() error = %v, want ErrHandshakeState", err)
	}
	if _, err := bootstrap.NewSession(); !errors.Is(err, ErrHandshakeState) {
		t.Fatalf("second Bootstrap NewSession() error = %v, want ErrHandshakeState", err)
	}
	return hostSession, bootstrapSession, evidence, sessionID
}

func sessionMessage(evidence HandshakeEvidence, sessionID string, messageType MessageType, body any) Envelope {
	raw, _ := json.Marshal(body)
	return Envelope{
		ProtocolVersion:      ProtocolVersion,
		Type:                 messageType,
		MessageID:            "message-03",
		SessionID:            sessionID,
		RuntimeIdentity:      evidence.RuntimeIdentity,
		AttachmentGeneration: evidence.AttachmentGeneration,
		Body:                 raw,
	}
}

func TestSessionRequiresCompletedHandshake(t *testing.T) {
	evidence := handshakeTestEvidence()
	host, err := NewHostHandshake(evidence, strings.Repeat("c", 64), strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.NewSession(); !errors.Is(err, ErrHandshakeState) {
		t.Fatalf("NewSession before handshake error = %v, want ErrHandshakeState", err)
	}
	_, _, _, _ = establishedSessionPair(t)
}

func TestSessionTracksInboundAndOutboundIndependently(t *testing.T) {
	host, bootstrap, evidence, sessionID := establishedSessionPair(t)
	outbound := sessionMessage(evidence, sessionID, StatusRequest, StatusRequestBody{})
	prepared, err := host.PrepareOutbound(outbound)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Sequence != 3 {
		t.Fatalf("outbound sequence = %d, want 3", prepared.Sequence)
	}
	if err := bootstrap.AcceptInbound(prepared); err != nil {
		t.Fatal(err)
	}

	response := sessionMessage(evidence, sessionID, StatusResponse, StatusResponseBody{
		State: StateDormant, PayloadObservation: PayloadAbsent,
	})
	preparedResponse, err := bootstrap.PrepareOutbound(response)
	if err != nil {
		t.Fatal(err)
	}
	if preparedResponse.Sequence != 3 {
		t.Fatalf("opposite direction sequence = %d, want 3", preparedResponse.Sequence)
	}
	if err := host.AcceptInbound(preparedResponse); err != nil {
		t.Fatal(err)
	}

	next := sessionMessage(evidence, sessionID, Heartbeat, HeartbeatBody{
		State: StateDormant, PayloadObservation: PayloadAbsent,
	})
	preparedNext, err := host.PrepareOutbound(next)
	if err != nil {
		t.Fatal(err)
	}
	if preparedNext.Sequence != 4 {
		t.Fatalf("next outbound sequence = %d, want 4", preparedNext.Sequence)
	}
}

func TestSessionFailsClosedOnInboundViolation(t *testing.T) {
	host, bootstrap, evidence, sessionID := establishedSessionPair(t)
	valid := sessionMessage(evidence, sessionID, StatusRequest, StatusRequestBody{})
	valid.Sequence = 4 // The first post-binding message must be sequence 3.
	if err := bootstrap.AcceptInbound(valid); !errors.Is(err, ErrSequenceViolation) {
		t.Fatalf("AcceptInbound() error = %v, want ErrSequenceViolation", err)
	}
	if !bootstrap.Failed() {
		t.Fatal("session should be failed")
	}
	if err := bootstrap.AcceptInbound(valid); !errors.Is(err, ErrSequenceState) {
		t.Fatalf("AcceptInbound after violation = %v, want ErrSequenceState", err)
	}
	if _, err := bootstrap.PrepareOutbound(sessionMessage(evidence, sessionID, StatusResponse, StatusResponseBody{
		State: StateDormant, PayloadObservation: PayloadAbsent,
	})); !errors.Is(err, ErrSequenceState) {
		t.Fatalf("PrepareOutbound after violation = %v, want ErrSequenceState", err)
	}
	if host.Failed() {
		t.Fatal("peer session must remain independent until its transport owner closes it")
	}
}

func TestSessionOutboundOwnsSequenceAndFailsOnCallerOverride(t *testing.T) {
	session, _, evidence, sessionID := establishedSessionPair(t)
	message := sessionMessage(evidence, sessionID, StatusRequest, StatusRequestBody{})
	message.Sequence = 9
	if _, err := session.PrepareOutbound(message); !errors.Is(err, ErrSequenceViolation) {
		t.Fatalf("PrepareOutbound() error = %v, want ErrSequenceViolation", err)
	}
	if !session.Failed() {
		t.Fatal("session should fail after caller-supplied sequence")
	}
}

func TestSessionSerializesConcurrentOutboundSequenceAllocation(t *testing.T) {
	session, _, evidence, sessionID := establishedSessionPair(t)
	const count = 32
	sequences := make(chan uint64, count)
	errs := make(chan error, count)
	var wait sync.WaitGroup
	for i := 0; i < count; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			message := sessionMessage(evidence, sessionID, StatusRequest, StatusRequestBody{})
			prepared, err := session.PrepareOutbound(message)
			if err != nil {
				errs <- err
				return
			}
			sequences <- prepared.Sequence
		}()
	}
	wait.Wait()
	close(sequences)
	close(errs)
	for err := range errs {
		t.Fatalf("PrepareOutbound() error: %v", err)
	}
	seen := make(map[uint64]bool, count)
	for sequence := range sequences {
		if sequence < 3 || sequence >= 3+count || seen[sequence] {
			t.Fatalf("invalid or duplicate allocated sequence: %d", sequence)
		}
		seen[sequence] = true
	}
	if len(seen) != count {
		t.Fatalf("allocated %d unique sequences, want %d", len(seen), count)
	}
}
