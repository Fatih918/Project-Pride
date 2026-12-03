package bootstraptransport

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"time"

	"pride-plugin-module/bootstrapprotocol"
	"pride-plugin-module/host/runtimeattachment"
)

const defaultHandshakeTimeout = 5 * time.Second

var (
	ErrMissingDependency  = errors.New("missing bootstrap transport dependency")
	ErrPeerAuthentication = errors.New("bootstrap peer authentication failed")
	ErrHandshake          = errors.New("bootstrap v2 connection handshake failed")
)

// PeerAuthenticator must authenticate the connected OS peer against the exact
// host-owned process-generation record before any Bootstrap protocol bytes are
// exchanged. Implementations must fail closed when peer identity is ambiguous.
type PeerAuthenticator interface {
	Authenticate(context.Context, net.Conn, runtimeattachment.ProcessLocator) error
}

// Connection owns one authenticated, fully handshaken Bootstrap v2 connection.
// The dispatcher and session are bound to this connection and must not be reused
// after Close or after any transport/protocol failure.
type Connection struct {
	SessionConn *bootstrapprotocol.SessionConn
	Dispatcher  *bootstrapprotocol.Dispatcher
}

// Close permanently fails the logical session and closes its underlying stream.
func (c *Connection) Close() error {
	if c == nil || c.SessionConn == nil {
		return nil
	}
	return c.SessionConn.Close()
}

// EstablishHostConnection authenticates the OS peer, performs the complete
// two-stage Bootstrap v2 handshake, and returns a connection-bound session.
// It never invokes Runtime IPC v1 and never authorizes or activates a payload.
func EstablishHostConnection(
	ctx context.Context,
	conn net.Conn,
	expectedProcess runtimeattachment.ProcessLocator,
	evidence bootstrapprotocol.HandshakeEvidence,
	authenticator PeerAuthenticator,
) (_ *Connection, returnErr error) {
	if ctx == nil || conn == nil || authenticator == nil ||
		expectedProcess.Validate(true) != nil {
		if conn != nil {
			_ = conn.Close()
		}
		return nil, ErrMissingDependency
	}
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if evidence.RuntimeIdentity.Validate() != nil || evidence.AttachmentGeneration == 0 {
		_ = conn.Close()
		return nil, ErrHandshake
	}

	deadline := time.Now().Add(defaultHandshakeTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: set handshake deadline", ErrHandshake)
	}
	established := false
	defer func() {
		if !established {
			_ = conn.Close()
		}
	}()

	// OS peer authentication is deliberately the first operation. A successful
	// protocol challenge alone is not process authentication.
	if err := authenticator.Authenticate(ctx, conn, expectedProcess); err != nil {
		return nil, errors.Join(ErrPeerAuthentication, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	challenge, err := randomHex(32)
	if err != nil {
		return nil, fmt.Errorf("%w: generate challenge", ErrHandshake)
	}
	sessionID, err := randomHex(32)
	if err != nil {
		return nil, fmt.Errorf("%w: generate session identifier", ErrHandshake)
	}
	hostMessageID, err := randomMessageID()
	if err != nil {
		return nil, fmt.Errorf("%w: generate host message identifier", ErrHandshake)
	}
	statusMessageID, err := randomMessageID()
	if err != nil {
		return nil, fmt.Errorf("%w: generate status message identifier", ErrHandshake)
	}

	handshake, err := bootstrapprotocol.NewHostHandshake(evidence, challenge, sessionID)
	if err != nil {
		return nil, fmt.Errorf("%w: initialize handshake", ErrHandshake)
	}
	hostHello, err := handshake.Start(hostMessageID)
	if err != nil {
		return nil, fmt.Errorf("%w: create host hello", ErrHandshake)
	}
	if err := bootstrapprotocol.WriteMessage(conn, hostHello); err != nil {
		return nil, fmt.Errorf("%w: send host hello", ErrHandshake)
	}

	bootstrapHello, err := bootstrapprotocol.ReadMessage(conn)
	if err != nil {
		return nil, fmt.Errorf("%w: receive bootstrap hello", ErrHandshake)
	}
	bindingRequest, err := handshake.AcceptBootstrapHello(bootstrapHello, statusMessageID)
	if err != nil {
		return nil, fmt.Errorf("%w: validate bootstrap hello", ErrHandshake)
	}
	if err := bootstrapprotocol.WriteMessage(conn, bindingRequest); err != nil {
		return nil, fmt.Errorf("%w: send session binding", ErrHandshake)
	}

	statusResponse, err := bootstrapprotocol.ReadMessage(conn)
	if err != nil {
		return nil, fmt.Errorf("%w: receive session binding response", ErrHandshake)
	}
	if err := handshake.AcceptStatusResponse(statusResponse); err != nil {
		return nil, fmt.Errorf("%w: validate session binding response", ErrHandshake)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	session, err := handshake.NewSession()
	if err != nil {
		return nil, fmt.Errorf("%w: create protocol session", ErrHandshake)
	}
	sessionConn, err := bootstrapprotocol.NewSessionConn(conn, session)
	if err != nil {
		return nil, fmt.Errorf("%w: create session transport", ErrHandshake)
	}
	dispatcher, err := bootstrapprotocol.NewDispatcher(
		bootstrapprotocol.RoleHost,
		evidence.RuntimeIdentity,
		evidence.AttachmentGeneration,
		sessionID,
	)
	if err != nil {
		_ = sessionConn.Close()
		return nil, fmt.Errorf("%w: create host dispatcher", ErrHandshake)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = sessionConn.Close()
		return nil, fmt.Errorf("%w: clear handshake deadline", ErrHandshake)
	}

	established = true
	return &Connection{SessionConn: sessionConn, Dispatcher: dispatcher}, nil
}

func randomHex(size int) (string, error) {
	if size <= 0 || size > 64 {
		return "", ErrHandshake
	}
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func randomMessageID() (string, error) {
	value, err := randomHex(16)
	if err != nil {
		return "", err
	}
	return "host-" + value, nil
}
