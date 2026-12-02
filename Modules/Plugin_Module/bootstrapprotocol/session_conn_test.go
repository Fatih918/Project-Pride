package bootstrapprotocol

import (
	"errors"
	"net"
	"testing"
)

func TestSessionConnSendsAndReceivesSequencedFrames(t *testing.T) {
	hostSession, bootstrapSession, evidence, sessionID := establishedSessionPair(t)
	hostStream, bootstrapStream := net.Pipe()
	host, err := NewSessionConn(hostStream, hostSession)
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := NewSessionConn(bootstrapStream, bootstrapSession)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	defer bootstrap.Close()

	request := sessionMessage(evidence, sessionID, StatusRequest, StatusRequestBody{})
	sendErr := make(chan error, 1)
	go func() { sendErr <- host.Send(request) }()
	received, err := bootstrap.Receive()
	if err != nil {
		t.Fatalf("Receive() request: %v", err)
	}
	if err := <-sendErr; err != nil {
		t.Fatalf("Send() request: %v", err)
	}
	if received.Sequence != 3 || received.Type != StatusRequest {
		t.Fatalf("received request = type %q sequence %d", received.Type, received.Sequence)
	}

	response := sessionMessage(evidence, sessionID, StatusResponse, StatusResponseBody{
		State: StateDormant, PayloadObservation: PayloadAbsent,
	})
	go func() { sendErr <- bootstrap.Send(response) }()
	received, err = host.Receive()
	if err != nil {
		t.Fatalf("Receive() response: %v", err)
	}
	if err := <-sendErr; err != nil {
		t.Fatalf("Send() response: %v", err)
	}
	if received.Sequence != 3 || received.Type != StatusResponse {
		t.Fatalf("received response = type %q sequence %d", received.Type, received.Sequence)
	}
}

func TestSessionConnClosesOnInboundSequenceViolation(t *testing.T) {
	_, receiverSession, evidence, sessionID := establishedSessionPair(t)
	local, peer := net.Pipe()
	conn, err := NewSessionConn(local, receiverSession)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	message := sessionMessage(evidence, sessionID, Heartbeat, HeartbeatBody{
		State: StateDormant, PayloadObservation: PayloadAbsent,
	})
	message.Sequence = 9
	writeErr := make(chan error, 1)
	go func() { writeErr <- WriteMessage(peer, message) }()

	if _, err := conn.Receive(); !errors.Is(err, ErrSequenceViolation) {
		t.Fatalf("Receive() error = %v, want ErrSequenceViolation", err)
	}
	if !receiverSession.Failed() {
		t.Fatal("session must be failed after an inbound sequence violation")
	}
	if _, err := conn.Receive(); !errors.Is(err, ErrSequenceState) {
		t.Fatalf("Receive() after failure = %v, want ErrSequenceState", err)
	}
	_ = <-writeErr
}

func TestSessionConnClosesOnOutboundSequenceOverride(t *testing.T) {
	session, _, evidence, sessionID := establishedSessionPair(t)
	local, peer := net.Pipe()
	conn, err := NewSessionConn(local, session)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	message := sessionMessage(evidence, sessionID, StatusRequest, StatusRequestBody{})
	message.Sequence = 8
	if err := conn.Send(message); !errors.Is(err, ErrSequenceViolation) {
		t.Fatalf("Send() error = %v, want ErrSequenceViolation", err)
	}
	if !session.Failed() {
		t.Fatal("session must be failed after caller-supplied sequence")
	}
	if err := conn.Send(sessionMessage(evidence, sessionID, StatusRequest, StatusRequestBody{})); !errors.Is(err, ErrSequenceState) {
		t.Fatalf("Send() after failure = %v, want ErrSequenceState", err)
	}
}

func TestSessionConnClosesOnMalformedFrame(t *testing.T) {
	_, receiverSession, _, _ := establishedSessionPair(t)
	local, peer := net.Pipe()
	conn, err := NewSessionConn(local, receiverSession)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	writeErr := make(chan error, 1)
	go func() {
		_, err := peer.Write([]byte{0, 0, 0, 0})
		writeErr <- err
	}()
	if _, err := conn.Receive(); !errors.Is(err, ErrSessionTransport) {
		t.Fatalf("Receive() error = %v, want ErrSessionTransport", err)
	}
	if !receiverSession.Failed() {
		t.Fatal("session must be failed after malformed framing")
	}
	_ = <-writeErr
}
