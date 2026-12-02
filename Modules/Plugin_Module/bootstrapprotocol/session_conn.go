package bootstrapprotocol

import (
	"errors"
	"io"
	"sync"
)

var ErrSessionTransport = errors.New("bootstrap protocol session transport failed")

// SessionConn binds a completed protocol Session to one framed byte stream.
// Handshake messages must be exchanged before constructing SessionConn.
// A protocol, framing, or I/O failure permanently fails the session and closes
// the underlying stream; callers must establish a fresh connection and session.
type SessionConn struct {
	stream    io.ReadWriteCloser
	session   *Session
	sendMu    sync.Mutex
	receiveMu sync.Mutex
	closeOnce sync.Once
	closeErr  error
}

// NewSessionConn creates the post-handshake transport boundary for one stream.
func NewSessionConn(stream io.ReadWriteCloser, session *Session) (*SessionConn, error) {
	if stream == nil || session == nil || session.Failed() {
		return nil, ErrSequenceState
	}
	return &SessionConn{stream: stream, session: session}, nil
}

// Send allocates the next outbound sequence, validates the envelope, and writes
// one complete frame. A failed write closes the stream because the peer may
// have received a partial frame and the sequence cannot safely be retried.
func (c *SessionConn) Send(message Envelope) error {
	if c == nil || c.stream == nil || c.session == nil {
		return ErrSessionTransport
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()

	if c.session.Failed() {
		c.close()
		return ErrSequenceState
	}
	prepared, err := c.session.PrepareOutbound(message)
	if err != nil {
		c.fail()
		return err
	}
	if err := WriteMessage(c.stream, prepared); err != nil {
		c.fail()
		return errors.Join(ErrSessionTransport, err)
	}
	return nil
}

// Receive reads one complete frame and validates its inbound sequence before
// returning it to the caller for message dispatch. Any error closes the stream.
func (c *SessionConn) Receive() (Envelope, error) {
	if c == nil || c.stream == nil || c.session == nil {
		return Envelope{}, ErrSessionTransport
	}
	c.receiveMu.Lock()
	defer c.receiveMu.Unlock()

	if c.session.Failed() {
		c.close()
		return Envelope{}, ErrSequenceState
	}
	message, err := ReadMessage(c.stream)
	if err != nil {
		c.fail()
		return Envelope{}, errors.Join(ErrSessionTransport, err)
	}
	if err := c.session.AcceptInbound(message); err != nil {
		c.fail()
		return Envelope{}, err
	}
	return message, nil
}

// Close fails the logical session and closes the underlying stream exactly once.
func (c *SessionConn) Close() error {
	if c == nil {
		return nil
	}
	c.fail()
	return c.close()
}

func (c *SessionConn) fail() {
	if c == nil {
		return
	}
	if c.session != nil {
		c.session.Fail()
	}
	_ = c.close()
}

func (c *SessionConn) close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		if c.stream != nil {
			c.closeErr = c.stream.Close()
		}
	})
	return c.closeErr
}
