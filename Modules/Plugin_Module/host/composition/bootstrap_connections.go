// Package composition contains host-owned composition primitives for Plugin
// runtime components. It deliberately does not authorize or activate payloads.
package composition

import (
	"errors"
	"sync"

	"pride-plugin-module/host/bootstraptransport"
	"pride-plugin-module/host/runtimeattachment"
)

const MaxBootstrapConnections = 256

var (
	ErrInvalidBootstrapConnection = errors.New("invalid host bootstrap connection")
	ErrBootstrapConnectionLimit   = errors.New("host bootstrap connection capacity reached")
	ErrStaleAttachmentGeneration  = errors.New("stale host bootstrap attachment generation")
	ErrConnectionOwnerClosed      = errors.New("host bootstrap connection owner is closed")
)

// BootstrapConnectionOwner owns established Bootstrap v2 sessions for exact
// runtime identities. It accepts only fully authenticated connections produced
// by bootstraptransport.EstablishHostConnection; it does not perform peer
// authentication, protocol handshakes, authorization, or payload activation.
type BootstrapConnectionOwner struct {
	mu          sync.RWMutex
	connections map[runtimeattachment.RuntimeIdentity]ownedBootstrapConnection
	closed      bool
}

type ownedBootstrapConnection struct {
	attachmentGeneration int64
	connection           *bootstraptransport.Connection
}

func NewBootstrapConnectionOwner() *BootstrapConnectionOwner {
	return &BootstrapConnectionOwner{
		connections: make(map[runtimeattachment.RuntimeIdentity]ownedBootstrapConnection),
	}
}

// Adopt transfers ownership of an established connection to the Host.
// A connection for a newer attachment generation supersedes an older one.
// Replacing a connection at the same generation is permitted only after the
// caller has completed a fresh handshake; the old session is closed after the
// replacement is committed. Older generations are always rejected.
func (o *BootstrapConnectionOwner) Adopt(
	identity runtimeattachment.RuntimeIdentity,
	attachmentGeneration int64,
	connection *bootstraptransport.Connection,
) error {
	if o == nil || identity.Validate() != nil || attachmentGeneration < 1 ||
		connection == nil || connection.SessionConn == nil || connection.Dispatcher == nil {
		if connection != nil {
			_ = connection.Close()
		}
		return ErrInvalidBootstrapConnection
	}

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		_ = connection.Close()
		return ErrConnectionOwnerClosed
	}

	current, exists := o.connections[identity]
	if exists && attachmentGeneration < current.attachmentGeneration {
		o.mu.Unlock()
		_ = connection.Close()
		return ErrStaleAttachmentGeneration
	}
	if !exists && len(o.connections) >= MaxBootstrapConnections {
		o.mu.Unlock()
		_ = connection.Close()
		return ErrBootstrapConnectionLimit
	}

	o.connections[identity] = ownedBootstrapConnection{
		attachmentGeneration: attachmentGeneration,
		connection:           connection,
	}
	o.mu.Unlock()

	if exists && current.connection != connection {
		_ = current.connection.Close()
	}
	return nil
}

// Get returns a connection only when both the immutable runtime identity and
// the current attachment generation match. The returned pointer is borrowed;
// the owner remains responsible for closing it.
func (o *BootstrapConnectionOwner) Get(
	identity runtimeattachment.RuntimeIdentity,
	attachmentGeneration int64,
) (*bootstraptransport.Connection, bool) {
	if o == nil || identity.Validate() != nil || attachmentGeneration < 1 {
		return nil, false
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	if o.closed {
		return nil, false
	}
	current, exists := o.connections[identity]
	if !exists || current.attachmentGeneration != attachmentGeneration {
		return nil, false
	}
	return current.connection, true
}

// Remove closes the connection only if the supplied generation is still
// current. A delayed cleanup from an older runtime generation cannot remove a
// replacement connection.
func (o *BootstrapConnectionOwner) Remove(
	identity runtimeattachment.RuntimeIdentity,
	attachmentGeneration int64,
) bool {
	if o == nil || identity.Validate() != nil || attachmentGeneration < 1 {
		return false
	}
	o.mu.Lock()
	current, exists := o.connections[identity]
	if !exists || current.attachmentGeneration != attachmentGeneration {
		o.mu.Unlock()
		return false
	}
	delete(o.connections, identity)
	o.mu.Unlock()
	_ = current.connection.Close()
	return true
}


// RemoveConnection closes the exact session supplied by the caller only when
// it is still the current connection for the identity and attachment generation.
// This prevents a delayed disconnect callback from removing a same-generation
// replacement session.
func (o *BootstrapConnectionOwner) RemoveConnection(
	identity runtimeattachment.RuntimeIdentity,
	attachmentGeneration int64,
	expected *bootstraptransport.Connection,
) bool {
	if o == nil || identity.Validate() != nil || attachmentGeneration < 1 || expected == nil {
		return false
	}
	o.mu.Lock()
	current, exists := o.connections[identity]
	if !exists || current.attachmentGeneration != attachmentGeneration || current.connection != expected {
		o.mu.Unlock()
		return false
	}
	delete(o.connections, identity)
	o.mu.Unlock()
	_ = current.connection.Close()
	return true
}

// CloseAll permanently closes this owner and every session it owns. It is
// idempotent and prevents later connections from being adopted.
func (o *BootstrapConnectionOwner) CloseAll() {
	if o == nil {
		return
	}
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return
	}
	o.closed = true
	connections := make([]*bootstraptransport.Connection, 0, len(o.connections))
	for _, current := range o.connections {
		connections = append(connections, current.connection)
	}
	clear(o.connections)
	o.mu.Unlock()

	for _, connection := range connections {
		_ = connection.Close()
	}
}

// Len reports the number of currently owned sessions.
func (o *BootstrapConnectionOwner) Len() int {
	if o == nil {
		return 0
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	return len(o.connections)
}
