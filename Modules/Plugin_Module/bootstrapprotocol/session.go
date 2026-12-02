package bootstrapprotocol

import "sync"

// Session owns both sequence directions for one fully established connection.
// It is created from a completed handshake, never shared across reconnects,
// and must be discarded when the underlying transport closes.
type Session struct {
	mu       sync.Mutex
	inbound  *SessionSequenceTracker
	outbound *SessionSequenceTracker
	failed   bool
}

// NewSession creates the Host-side sequence boundary only after the complete
// challenge and session-binding handshake has succeeded.
func (h *HostHandshake) NewSession() (*Session, error) {
	if h == nil || h.state != hostHandshakeEstablished || h.sessionCreated {
		return nil, ErrHandshakeState
	}
	session, err := newSession(h.evidence, h.sessionID)
	if err != nil {
		return nil, err
	}
	h.sessionCreated = true
	return session, nil
}

// NewSession creates the Bootstrap-side sequence boundary only after the Host
// session binding has been accepted on this connection.
func (b *BootstrapHandshake) NewSession() (*Session, error) {
	if b == nil || b.state != bootstrapHandshakeEstablished || b.sessionCreated {
		return nil, ErrHandshakeState
	}
	session, err := newSession(b.evidence, b.sessionID)
	if err != nil {
		return nil, err
	}
	b.sessionCreated = true
	return session, nil
}

func newSession(evidence HandshakeEvidence, sessionID string) (*Session, error) {
	inbound, err := NewSessionSequenceTracker(evidence, sessionID)
	if err != nil {
		return nil, err
	}
	outbound, err := NewSessionSequenceTracker(evidence, sessionID)
	if err != nil {
		return nil, err
	}
	return &Session{inbound: inbound, outbound: outbound}, nil
}

// AcceptInbound validates and consumes the next message received from the
// remote peer. Any violation permanently fails the session; the transport
// owner must close the connection and must not attempt sequence resynchronization.
func (s *Session) AcceptInbound(message Envelope) error {
	if s == nil {
		return ErrSequenceState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed {
		return ErrSequenceState
	}
	if err := s.inbound.Accept(message); err != nil {
		s.failed = true
		return err
	}
	return nil
}

// PrepareOutbound assigns the next sequence number and validates the complete
// envelope before it is written to the transport. The caller must close the
// connection if the subsequent transport write fails, because the sequence
// has already been consumed. Callers must pass Sequence == 0; sequence numbers
// are owned exclusively by this session.
func (s *Session) PrepareOutbound(message Envelope) (Envelope, error) {
	if s == nil {
		return Envelope{}, ErrSequenceState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed {
		return Envelope{}, ErrSequenceState
	}
	if message.Sequence != 0 {
		s.failed = true
		return Envelope{}, ErrSequenceViolation
	}
	message.Sequence = s.outbound.next
	if err := s.outbound.Accept(message); err != nil {
		s.failed = true
		return Envelope{}, err
	}
	return message, nil
}

// Fail permanently closes the logical session after a transport or application
// failure. It does not close the underlying connection; that remains the
// responsibility of the transport owner.
func (s *Session) Fail() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.failed = true
	s.mu.Unlock()
}

// Failed reports whether this session has entered its terminal failed state.
func (s *Session) Failed() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failed
}
