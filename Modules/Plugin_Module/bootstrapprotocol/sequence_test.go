package bootstrapprotocol

import (
	"errors"
	"strings"
	"testing"
)

func sequenceTestMessage(t *testing.T, evidence HandshakeEvidence, sessionID string, sequence uint64) Envelope {
	t.Helper()
	message, err := newHandshakeEnvelope(StatusRequest, "status-"+strings.Repeat("x", int(sequence)), sequence, sessionID, evidence, StatusRequestBody{})
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func TestSessionSequenceTrackerAcceptsStrictlyIncreasingMessages(t *testing.T) {
	evidence := handshakeTestEvidence()
	sessionID := strings.Repeat("a", 64)
	tracker, err := NewSessionSequenceTracker(evidence, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	for _, sequence := range []uint64{3, 4, 5} {
		if err := tracker.Accept(sequenceTestMessage(t, evidence, sessionID, sequence)); err != nil {
			t.Fatalf("Accept(sequence %d): %v", sequence, err)
		}
	}
}

func TestSessionSequenceTrackerRejectsDuplicateSkippedAndReorderedMessages(t *testing.T) {
	tests := []struct {
		name      string
		sequences []uint64
	}{
		{name: "duplicate", sequences: []uint64{3, 3}},
		{name: "skipped", sequences: []uint64{3, 5}},
		{name: "reordered", sequences: []uint64{4}},
		{name: "initial sequence replay", sequences: []uint64{1}},
		{name: "binding sequence replay", sequences: []uint64{2}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			evidence := handshakeTestEvidence()
			sessionID := strings.Repeat("a", 64)
			tracker, err := NewSessionSequenceTracker(evidence, sessionID)
			if err != nil {
				t.Fatal(err)
			}
			for index, sequence := range test.sequences {
				err := tracker.Accept(sequenceTestMessage(t, evidence, sessionID, sequence))
				if index == 0 && sequence == 3 {
					if err != nil {
						t.Fatalf("first valid message rejected: %v", err)
					}
					continue
				}
				if !errors.Is(err, ErrSequenceViolation) {
					t.Fatalf("Accept(sequence %d) error = %v, want ErrSequenceViolation", sequence, err)
				}
				if err := tracker.Accept(sequenceTestMessage(t, evidence, sessionID, 3)); !errors.Is(err, ErrSequenceState) {
					t.Fatalf("tracker should remain failed, got %v", err)
				}
				return
			}
		})
	}
}

func TestSessionSequenceTrackerRejectsStaleAndCrossSessionMessages(t *testing.T) {
	evidence := handshakeTestEvidence()
	currentSession := strings.Repeat("a", 64)
	otherSession := strings.Repeat("b", 64)
	for _, sessionID := range []string{strings.Repeat("c", 64), otherSession} {
		tracker, err := NewSessionSequenceTracker(evidence, currentSession)
		if err != nil {
			t.Fatal(err)
		}
		if err := tracker.Accept(sequenceTestMessage(t, evidence, sessionID, 3)); !errors.Is(err, ErrSequenceViolation) {
			t.Fatalf("Accept(stale/cross session) error = %v, want ErrSequenceViolation", err)
		}
	}
}

func TestSessionSequenceTrackerRejectsIdentityAndGenerationMismatch(t *testing.T) {
	evidence := handshakeTestEvidence()
	sessionID := strings.Repeat("a", 64)
	tests := []struct {
		name   string
		mutate func(*Envelope)
	}{
		{name: "runtime identity", mutate: func(message *Envelope) {
			message.RuntimeIdentity.InstanceID = "another-instance"
		}},
		{name: "attachment generation", mutate: func(message *Envelope) {
			message.AttachmentGeneration++
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			tracker, err := NewSessionSequenceTracker(evidence, sessionID)
			if err != nil {
				t.Fatal(err)
			}
			message := sequenceTestMessage(t, evidence, sessionID, 3)
			test.mutate(&message)
			if err := tracker.Accept(message); !errors.Is(err, ErrSequenceViolation) {
				t.Fatalf("Accept() error = %v, want ErrSequenceViolation", err)
			}
		})
	}
}

func TestSessionSequenceTrackerDoesNotAdvanceAfterInvalidEnvelope(t *testing.T) {
	evidence := handshakeTestEvidence()
	sessionID := strings.Repeat("a", 64)
	tracker, err := NewSessionSequenceTracker(evidence, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	invalid := sequenceTestMessage(t, evidence, sessionID, 3)
	invalid.MessageID = ""
	if err := tracker.Accept(invalid); !errors.Is(err, ErrSequenceViolation) {
		t.Fatalf("Accept(invalid envelope) error = %v, want ErrSequenceViolation", err)
	}
	if err := tracker.Accept(sequenceTestMessage(t, evidence, sessionID, 3)); !errors.Is(err, ErrSequenceState) {
		t.Fatalf("tracker should remain failed after invalid envelope, got %v", err)
	}
}

func TestNewSessionSequenceTrackerRejectsInvalidBinding(t *testing.T) {
	evidence := handshakeTestEvidence()
	if _, err := NewSessionSequenceTracker(evidence, "invalid"); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("NewSessionSequenceTracker() error = %v, want ErrInvalidMessage", err)
	}
}
