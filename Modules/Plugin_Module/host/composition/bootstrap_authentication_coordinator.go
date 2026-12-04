package composition

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"pride-plugin-module/bootstrapprotocol"
	"pride-plugin-module/host/bootstraptransport"
	"pride-plugin-module/host/runtimeattachment"
)

var (
	ErrAttachmentNotSpawned      = errors.New("runtime attachment is not spawned")
	ErrBootstrapEvidenceMismatch = errors.New("bootstrap handshake evidence does not match runtime attachment")
)

// AuthenticatedBootstrapConnection is an unforgeable (outside this package)
// handoff from durable authentication to session ownership. Its fields remain
// private so callers cannot pair an arbitrary transport with an authenticated
// attachment identity or generation.
type AuthenticatedBootstrapConnection struct {
	mu                   sync.Mutex
	identity             runtimeattachment.RuntimeIdentity
	attachmentGeneration int64
	connection           *bootstraptransport.Connection
}

func (a *AuthenticatedBootstrapConnection) take() (
	runtimeattachment.RuntimeIdentity,
	int64,
	*bootstraptransport.Connection,
) {
	if a == nil {
		return runtimeattachment.RuntimeIdentity{}, 0, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	connection := a.connection
	a.connection = nil
	return a.identity, a.attachmentGeneration, connection
}

// Close releases a handoff that the caller decides not to adopt.
func (a *AuthenticatedBootstrapConnection) Close() error {
	_, _, connection := a.take()
	if connection == nil {
		return nil
	}
	return connection.Close()
}

// EstablishAuthenticatedBootstrapConnection performs OS peer authentication
// and the complete Bootstrap v2 handshake against the durable SPAWNED record.
// Only after both succeed does it commit SPAWNED -> AUTHENTICATED. The caller
// may then transfer the returned connection to BootstrapSessionCoordinator.
// Any failed validation or persistence attempt closes the transport.
func EstablishAuthenticatedBootstrapConnection(
	ctx context.Context,
	repository runtimeattachment.Repository,
	conn net.Conn,
	identity runtimeattachment.RuntimeIdentity,
	attachmentGeneration int64,
	evidence bootstrapprotocol.HandshakeEvidence,
	authenticator bootstraptransport.PeerAuthenticator,
) (_ *AuthenticatedBootstrapConnection, returnErr error) {
	if ctx == nil || repository == nil || conn == nil ||
		identity.Validate() != nil || attachmentGeneration < 1 ||
		authenticator == nil {
		if conn != nil {
			_ = conn.Close()
		}
		return nil, runtimeattachment.ErrInvalidRecord
	}
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return nil, err
	}

	record, err := repository.Get(ctx, identity.InstanceID)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if record.Identity != identity {
		_ = conn.Close()
		return nil, ErrAttachmentIdentityMismatch
	}
	if record.AttachmentGeneration != attachmentGeneration {
		_ = conn.Close()
		return nil, ErrAttachmentGenerationMismatch
	}
	if record.State != runtimeattachment.StateSpawned {
		_ = conn.Close()
		return nil, ErrAttachmentNotSpawned
	}
	if err := record.Process.Validate(true); err != nil {
		_ = conn.Close()
		return nil, err
	}

	expectedEvidenceIdentity := bootstrapprotocol.RuntimeIdentity{
		InstanceID:     identity.InstanceID,
		PluginID:       identity.PluginID,
		PluginVersion:  identity.PluginVersion,
		ArtifactSHA256: identity.ArtifactSHA256,
	}
	if evidence.RuntimeIdentity != expectedEvidenceIdentity ||
		evidence.AttachmentGeneration != uint64(attachmentGeneration) {
		_ = conn.Close()
		return nil, ErrBootstrapEvidenceMismatch
	}

	connection, err := bootstraptransport.EstablishHostConnection(
		ctx,
		conn,
		record.Process,
		evidence,
		authenticator,
	)
	if err != nil {
		return nil, err
	}
	established := false
	defer func() {
		if !established {
			_ = connection.Close()
		}
	}()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	next := record
	next.State = runtimeattachment.StateAuthenticated
	next.Revision++
	next.UpdatedAt = time.Now().UTC()
	if next.UpdatedAt.Before(record.UpdatedAt) {
		next.UpdatedAt = record.UpdatedAt
	}
	if err := next.Validate(); err != nil {
		return nil, err
	}
	if err := repository.CompareAndSwap(ctx, next, record.Revision); err != nil {
		return nil, err
	}

	established = true
	return &AuthenticatedBootstrapConnection{
		identity:             identity,
		attachmentGeneration: attachmentGeneration,
		connection:           connection,
	}, nil
}
