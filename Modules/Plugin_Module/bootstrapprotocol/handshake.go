package bootstrapprotocol

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
)

var (
	ErrHandshakeState    = errors.New("invalid bootstrap handshake state")
	ErrHandshakeRejected = errors.New("bootstrap handshake rejected")
)

// HandshakeEvidence contains host-owned immutable evidence used by both sides
// of one Bootstrap Protocol v2 connection. The caller must obtain and verify
// this evidence independently; this type does not authenticate an OS process.
type HandshakeEvidence struct {
	RuntimeIdentity            RuntimeIdentity
	AttachmentGeneration       uint64
	ConfigurationSchemaVersion string
	ConfigurationDigest        string
	BootstrapVersion           string
	BootstrapSHA256            string
}

func (e HandshakeEvidence) validate() error {
	if e.RuntimeIdentity.Validate() != nil ||
		e.AttachmentGeneration == 0 ||
		!boundedText(e.ConfigurationSchemaVersion, 64) ||
		!hex256Pattern.MatchString(e.ConfigurationDigest) ||
		!boundedText(e.BootstrapVersion, 128) ||
		!hex256Pattern.MatchString(e.BootstrapSHA256) {
		return ErrInvalidMessage
	}
	return nil
}

type hostHandshakeState uint8

const (
	hostHandshakeNew hostHandshakeState = iota
	hostHandshakeAwaitingBootstrap
	hostHandshakeAwaitingBinding
	hostHandshakeEstablished
	hostHandshakeFailed
)

// HostHandshake enforces the Host side of the v2 initial handshake.
// A new instance must be created for every authenticated connection.
type HostHandshake struct {
	evidence       HandshakeEvidence
	challenge      string
	sessionID      string
	state          hostHandshakeState
	sessionCreated bool
}

// NewHostHandshake creates a handshake after the caller has authenticated the
// peer at the OS transport boundary and generated fresh challenge/session IDs.
// This constructor does not generate randomness or authenticate the peer.
func NewHostHandshake(evidence HandshakeEvidence, challenge, sessionID string) (*HostHandshake, error) {
	if err := evidence.validate(); err != nil {
		return nil, err
	}
	if !hex256Pattern.MatchString(challenge) || !hex256Pattern.MatchString(sessionID) {
		return nil, ErrInvalidMessage
	}
	return &HostHandshake{evidence: evidence, challenge: challenge, sessionID: sessionID}, nil
}

// Start emits the first Host message for this connection.
func (h *HostHandshake) Start(messageID string) (Envelope, error) {
	if h == nil || h.state != hostHandshakeNew {
		return Envelope{}, ErrHandshakeState
	}
	message, err := newHandshakeEnvelope(HostHello, messageID, 1, "", h.evidence, HostHelloBody{
		Challenge: h.challenge,
	})
	if err != nil {
		return Envelope{}, err
	}
	h.state = hostHandshakeAwaitingBootstrap
	return message, nil
}

// AcceptBootstrapHello validates the Bootstrap's challenge echo and immutable
// evidence, then emits the mandatory sequence-2 session-binding request.
func (h *HostHandshake) AcceptBootstrapHello(message Envelope, statusMessageID string) (Envelope, error) {
	if h == nil || h.state != hostHandshakeAwaitingBootstrap {
		return Envelope{}, ErrHandshakeState
	}
	if err := validateHandshakeEnvelope(message, BootstrapHello, 1, "", h.evidence); err != nil {
		h.state = hostHandshakeFailed
		return Envelope{}, err
	}
	var body BootstrapHelloBody
	if err := decodeBody(message.Body, &body); err != nil ||
		subtle.ConstantTimeCompare([]byte(body.ChallengeEcho), []byte(h.challenge)) != 1 ||
		body.ConfigurationSchemaVersion != h.evidence.ConfigurationSchemaVersion ||
		body.ConfigurationDigest != h.evidence.ConfigurationDigest ||
		body.BootstrapVersion != h.evidence.BootstrapVersion ||
		body.BootstrapSHA256 != h.evidence.BootstrapSHA256 ||
		body.State != StateDormant || body.PayloadPresent {
		h.state = hostHandshakeFailed
		return Envelope{}, ErrHandshakeRejected
	}
	request, err := newHandshakeEnvelope(StatusRequest, statusMessageID, 2, h.sessionID, h.evidence, StatusRequestBody{})
	if err != nil {
		return Envelope{}, err
	}
	h.state = hostHandshakeAwaitingBinding
	return request, nil
}

// AcceptStatusResponse establishes the Host session only after the Bootstrap
// confirms the Host-generated session ID on the same connection.
func (h *HostHandshake) AcceptStatusResponse(message Envelope) error {
	if h == nil || h.state != hostHandshakeAwaitingBinding {
		return ErrHandshakeState
	}
	if err := validateHandshakeEnvelope(message, StatusResponse, 2, h.sessionID, h.evidence); err != nil {
		h.state = hostHandshakeFailed
		return err
	}
	var body StatusResponseBody
	if err := decodeBody(message.Body, &body); err != nil ||
		body.State != StateDormant || body.PayloadObservation != PayloadAbsent ||
		body.PayloadGeneration != nil || body.LastOperationID != nil {
		h.state = hostHandshakeFailed
		return ErrHandshakeRejected
	}
	h.state = hostHandshakeEstablished
	return nil
}

func (h *HostHandshake) Established() bool {
	return h != nil && h.state == hostHandshakeEstablished
}

type bootstrapHandshakeState uint8

const (
	bootstrapHandshakeNew bootstrapHandshakeState = iota
	bootstrapHandshakeAwaitingBinding
	bootstrapHandshakeEstablished
	bootstrapHandshakeFailed
)

// BootstrapHandshake enforces the Bootstrap side of the initial v2 handshake.
// It must be instantiated per accepted connection so a session ID is never
// reusable on a different connection.
type BootstrapHandshake struct {
	evidence       HandshakeEvidence
	sessionID      string
	state          bootstrapHandshakeState
	sessionCreated bool
}

func NewBootstrapHandshake(evidence HandshakeEvidence, initialState State, payloadPresent bool) (*BootstrapHandshake, error) {
	if err := evidence.validate(); err != nil {
		return nil, err
	}
	if initialState != StateDormant || payloadPresent {
		return nil, ErrHandshakeRejected
	}
	return &BootstrapHandshake{evidence: evidence}, nil
}

// AcceptHostHello validates the initial Host challenge and returns the
// Bootstrap's sequence-1 response with an empty session ID.
func (b *BootstrapHandshake) AcceptHostHello(message Envelope, responseMessageID string) (Envelope, error) {
	if b == nil || b.state != bootstrapHandshakeNew {
		return Envelope{}, ErrHandshakeState
	}
	if err := validateHandshakeEnvelope(message, HostHello, 1, "", b.evidence); err != nil {
		b.state = bootstrapHandshakeFailed
		return Envelope{}, err
	}
	var body HostHelloBody
	if err := decodeBody(message.Body, &body); err != nil || !hex256Pattern.MatchString(body.Challenge) {
		b.state = bootstrapHandshakeFailed
		return Envelope{}, ErrHandshakeRejected
	}
	response, err := newHandshakeEnvelope(BootstrapHello, responseMessageID, 1, "", b.evidence, BootstrapHelloBody{
		ChallengeEcho:              body.Challenge,
		ConfigurationSchemaVersion: b.evidence.ConfigurationSchemaVersion,
		ConfigurationDigest:        b.evidence.ConfigurationDigest,
		BootstrapVersion:           b.evidence.BootstrapVersion,
		BootstrapSHA256:            b.evidence.BootstrapSHA256,
		State:                      StateDormant,
		PayloadPresent:             false,
	})
	if err != nil {
		return Envelope{}, err
	}
	b.state = bootstrapHandshakeAwaitingBinding
	return response, nil
}

// AcceptSessionBinding accepts only the first sequence-2 status request on
// this connection, binds its Host-generated session ID, and replies at seq 2.
func (b *BootstrapHandshake) AcceptSessionBinding(message Envelope, responseMessageID string) (Envelope, error) {
	if b == nil || b.state != bootstrapHandshakeAwaitingBinding {
		return Envelope{}, ErrHandshakeState
	}
	if message.Type != StatusRequest || message.Sequence != 2 ||
		!hex256Pattern.MatchString(message.SessionID) ||
		validateHandshakeEnvelope(message, StatusRequest, 2, message.SessionID, b.evidence) != nil {
		b.state = bootstrapHandshakeFailed
		return Envelope{}, ErrHandshakeRejected
	}
	response, err := newHandshakeEnvelope(StatusResponse, responseMessageID, 2, message.SessionID, b.evidence, StatusResponseBody{
		State:              StateDormant,
		PayloadObservation: PayloadAbsent,
	})
	if err != nil {
		return Envelope{}, err
	}
	b.sessionID = message.SessionID
	b.state = bootstrapHandshakeEstablished
	return response, nil
}

func (b *BootstrapHandshake) Established() bool {
	return b != nil && b.state == bootstrapHandshakeEstablished
}

func newHandshakeEnvelope(messageType MessageType, messageID string, sequence uint64, sessionID string, evidence HandshakeEvidence, body any) (Envelope, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return Envelope{}, fmt.Errorf("%w: encode handshake body: %v", ErrInvalidMessage, err)
	}
	message := Envelope{
		ProtocolVersion:      ProtocolVersion,
		Type:                 messageType,
		MessageID:            messageID,
		Sequence:             sequence,
		SessionID:            sessionID,
		RuntimeIdentity:      evidence.RuntimeIdentity,
		AttachmentGeneration: evidence.AttachmentGeneration,
		Body:                 raw,
	}
	if err := message.Validate(); err != nil {
		return Envelope{}, err
	}
	return message, nil
}

func validateHandshakeEnvelope(message Envelope, messageType MessageType, sequence uint64, sessionID string, evidence HandshakeEvidence) error {
	if err := message.Validate(); err != nil {
		return err
	}
	if message.Type != messageType || message.Sequence != sequence || message.SessionID != sessionID ||
		message.RuntimeIdentity != evidence.RuntimeIdentity ||
		message.AttachmentGeneration != evidence.AttachmentGeneration ||
		message.OperationID != nil {
		return ErrHandshakeRejected
	}
	return nil
}
