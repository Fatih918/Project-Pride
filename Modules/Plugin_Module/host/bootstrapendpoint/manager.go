// Package bootstrapendpoint owns Host-created Bootstrap v2 listener endpoints.
// Platform factories are responsible for private workspace creation, endpoint
// security, kernel peer identity capture, and exact-resource cleanup.
package bootstrapendpoint

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"

	"pride-plugin-module/host/runtimeattachment"
)

const MaxEndpoints = 256

var (
	ErrInvalidRequest      = errors.New("invalid bootstrap endpoint request")
	ErrEndpointLimit       = errors.New("bootstrap endpoint capacity reached")
	ErrEndpointExists      = errors.New("bootstrap endpoint already exists for runtime identity")
	ErrStaleGeneration     = errors.New("stale bootstrap endpoint attachment generation")
	ErrManagerClosed       = errors.New("bootstrap endpoint manager is closed")
	ErrEndpointUnavailable = errors.New("bootstrap endpoint is unavailable")
)

// Platform identifies the OS-specific endpoint implementation selected by
// the Host. It does not imply that Plugin payload activation is supported.
type Platform string

const (
	PlatformLinux   Platform = "linux"
	PlatformDarwin  Platform = "darwin"
	PlatformWindows Platform = "windows"
)

type Request struct {
	Identity             runtimeattachment.RuntimeIdentity
	AttachmentGeneration int64
	Platform             Platform
}

func (r Request) Validate() error {
	if r.Identity.Validate() != nil || r.AttachmentGeneration < 1 {
		return ErrInvalidRequest
	}
	switch r.Platform {
	case PlatformLinux, PlatformDarwin, PlatformWindows:
		return nil
	default:
		return ErrInvalidRequest
	}
}

// Descriptor contains opaque, host-owned locators. EndpointLocator may be a
// Unix socket path or a Windows named-pipe name; callers must not interpret it.
type Descriptor struct {
	WorkspaceLocator string
	EndpointLocator  string
}

func (d Descriptor) Validate() error {
	if !validLocator(d.WorkspaceLocator) || !validLocator(d.EndpointLocator) {
		return ErrInvalidRequest
	}
	return nil
}

func validLocator(value string) bool {
	if strings.TrimSpace(value) == "" || len(value) > 1024 {
		return false
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// PeerIdentity contains kernel-reported identity captured by the endpoint
// implementation. PID is a lookup hint only; process-generation, effective
// OS identity, and executable identity must be verified separately.
type PeerIdentity struct {
	PID int64
	UID uint32
	GID uint32
}

// PeerConnection is one accepted transport stream and its kernel-derived peer
// identity. The caller owns Conn after AcceptPeer succeeds.
type PeerConnection struct {
	Conn net.Conn
	Peer PeerIdentity
}

// Endpoint owns the listener and the exact private workspace used by it.
// Close must be idempotent, stop pending accepts, close endpoint-owned accepted
// streams, and remove only resources proven to belong to this endpoint.
type Endpoint interface {
	Descriptor() Descriptor
	AcceptPeer(context.Context) (PeerConnection, error)
	Close() error
}

// Factory creates a private workspace and a secured Bootstrap endpoint.
// If creation fails after allocating resources, the factory must clean them
// before returning. Implementations must reject symlinks and unsafe ownership.
type Factory interface {
	Create(context.Context, Request) (Endpoint, error)
}

type managedEndpoint struct {
	generation int64
	endpoint   Endpoint
	descriptor Descriptor
}

// Manager serializes endpoint creation and ownership. A newer generation does
// not silently replace an existing endpoint: callers must first remove the
// old generation after its lifecycle has been reconciled.
type Manager struct {
	mu        sync.RWMutex
	factory   Factory
	endpoints map[runtimeattachment.RuntimeIdentity]managedEndpoint
	closed    bool
}

func NewManager(factory Factory) (*Manager, error) {
	if factory == nil {
		return nil, ErrInvalidRequest
	}
	return &Manager{
		factory:   factory,
		endpoints: make(map[runtimeattachment.RuntimeIdentity]managedEndpoint),
	}, nil
}

// Create creates and adopts one endpoint for an exact runtime attachment.
// The returned descriptor must be persisted with the matching attachment
// record before the Bootstrap process is launched.
func (m *Manager) Create(ctx context.Context, request Request) (Descriptor, error) {
	if m == nil || ctx == nil || request.Validate() != nil {
		return Descriptor{}, ErrInvalidRequest
	}
	if err := ctx.Err(); err != nil {
		return Descriptor{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Descriptor{}, ErrManagerClosed
	}
	if current, exists := m.endpoints[request.Identity]; exists {
		if request.AttachmentGeneration < current.generation {
			return Descriptor{}, ErrStaleGeneration
		}
		return Descriptor{}, ErrEndpointExists
	}
	if len(m.endpoints) >= MaxEndpoints {
		return Descriptor{}, ErrEndpointLimit
	}

	endpoint, err := m.factory.Create(ctx, request)
	if err != nil {
		return Descriptor{}, err
	}
	if endpoint == nil {
		return Descriptor{}, ErrEndpointUnavailable
	}
	descriptor := endpoint.Descriptor()
	if descriptor.Validate() != nil {
		_ = endpoint.Close()
		return Descriptor{}, ErrEndpointUnavailable
	}
	if err := ctx.Err(); err != nil {
		_ = endpoint.Close()
		return Descriptor{}, err
	}

	m.endpoints[request.Identity] = managedEndpoint{
		generation: request.AttachmentGeneration,
		endpoint:   endpoint,
		descriptor: descriptor,
	}
	return descriptor, nil
}

// Get returns the endpoint only for the exact immutable identity and
// attachment generation. The endpoint is borrowed; Manager retains ownership.
func (m *Manager) Get(identity runtimeattachment.RuntimeIdentity, generation int64) (Endpoint, Descriptor, bool) {
	if m == nil || identity.Validate() != nil || generation < 1 {
		return nil, Descriptor{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return nil, Descriptor{}, false
	}
	current, ok := m.endpoints[identity]
	if !ok || current.generation != generation {
		return nil, Descriptor{}, false
	}
	return current.endpoint, current.descriptor, true
}

// Remove closes an endpoint only when its attachment generation is still
// current. A delayed cleanup cannot remove a newer endpoint.
func (m *Manager) Remove(identity runtimeattachment.RuntimeIdentity, generation int64) bool {
	if m == nil || identity.Validate() != nil || generation < 1 {
		return false
	}
	m.mu.Lock()
	current, ok := m.endpoints[identity]
	if !ok || current.generation != generation {
		m.mu.Unlock()
		return false
	}
	delete(m.endpoints, identity)
	m.mu.Unlock()
	_ = current.endpoint.Close()
	return true
}

// CloseAll permanently stops endpoint creation and closes every owned
// endpoint. It is intended for Host shutdown after new launches are stopped.
func (m *Manager) CloseAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	endpoints := make([]Endpoint, 0, len(m.endpoints))
	for _, current := range m.endpoints {
		endpoints = append(endpoints, current.endpoint)
	}
	clear(m.endpoints)
	m.mu.Unlock()

	for _, endpoint := range endpoints {
		_ = endpoint.Close()
	}
}

func (m *Manager) Len() int {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.endpoints)
}
