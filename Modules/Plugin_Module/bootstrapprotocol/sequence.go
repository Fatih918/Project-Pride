package bootstrapprotocol

import (
	"errors"
	"fmt"
)

var (
	ErrSequenceViolation = errors.New("bootstrap protocol sequence violation")
	ErrSequenceState     = errors.New("invalid bootstrap protocol sequence tracker state")
)

// SessionSequenceTracker validates one sender's messages for one authenticated
// session. Create independent trackers for Host-to-Bootstrap and
// Bootstrap-to-Host traffic. A tracker is connection-scoped and must never be
// reused after reconnect.
//
// The initial hello and session-binding exchange consume sequences 1 and 2.
// Therefore a tracker created after successful session establishment expects 3.
type SessionSequenceTracker struct {
	evidence  HandshakeEvidence
	sessionID string
	next      uint64
	failed    bool
	exhausted bool
}

// NewSessionSequenceTracker creates a tracker for an established session.
// It does not authenticate the peer or establish the session itself.
func NewSessionSequenceTracker(evidence HandshakeEvidence, sessionID string) (*SessionSequenceTracker, error) {
	if err := evidence.validate(); err != nil {
		return nil, err
	}
	if !hex256Pattern.MatchString(sessionID) {
		return nil, ErrInvalidMessage
	}
	return &SessionSequenceTracker{
		evidence:  evidence,
		sessionID: sessionID,
		next:      3,
	}, nil
}

// Accept validates and consumes the next message from this sender. Any
// violation permanently fails this tracker; callers must terminate the
// connection rather than attempt to resynchronize.
func (t *SessionSequenceTracker) Accept(message Envelope) error {
	if t == nil || t.failed || t.exhausted || t.next < 3 {
		return ErrSequenceState
	}
	if err := message.Validate(); err != nil {
		t.failed = true
		return fmt.Errorf("%w: %v", ErrSequenceViolation, err)
	}
	if message.SessionID != t.sessionID ||
		message.Sequence != t.next ||
		message.RuntimeIdentity != t.evidence.RuntimeIdentity ||
		message.AttachmentGeneration != t.evidence.AttachmentGeneration {
		t.failed = true
		return ErrSequenceViolation
	}
	if t.next == ^uint64(0) {
		t.exhausted = true
		return nil
	}
	t.next++
	return nil
}
