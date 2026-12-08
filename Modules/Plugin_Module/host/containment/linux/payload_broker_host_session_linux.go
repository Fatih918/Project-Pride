//go:build linux

package linux

import (
	"context"
	"errors"
	"sync"
)

var (
	ErrPayloadBrokerHostSession     = errors.New("invalid payload broker Host session state")
	ErrPayloadBrokerSessionMismatch = errors.New("cgroup request Host session does not match active Host session")
)

// PayloadBrokerHostStatePublisherPort is the narrow publication capability
// required by the Host session coordinator.
type PayloadBrokerHostStatePublisherPort interface {
	Publish(context.Context, string) (PayloadBrokerHostStatePublication, error)
}

// PayloadBrokerHostSession owns one unpredictable Host session identifier.
// It publishes a new-session snapshot before the Host accepts runtime work,
// and exposes the identifier that trusted composition must attach to every
// cgroup provisioning request in this process.
type PayloadBrokerHostSession struct {
	mu        sync.Mutex
	publisher PayloadBrokerHostStatePublisherPort
	sessionID string
	started   bool
}

func NewPayloadBrokerHostSession(publisher PayloadBrokerHostStatePublisherPort) (*PayloadBrokerHostSession, error) {
	if publisher == nil {
		return nil, ErrPayloadBrokerHostSession
	}
	sessionID, err := NewPayloadBrokerHostSessionID()
	if err != nil {
		return nil, err
	}
	return &PayloadBrokerHostSession{publisher: publisher, sessionID: sessionID}, nil
}

// Start publishes the new session before the Host exposes Runtime Start or
// recovery-driven runtime operations. A fresh random identifier causes the
// publisher to emit an empty identity snapshot, invalidating prior-session
// broker identities. A failed publication leaves the session unstarted.
func (s *PayloadBrokerHostSession) Start(ctx context.Context) error {
	if s == nil || s.publisher == nil || ctx == nil || s.sessionID == "" {
		return ErrPayloadBrokerHostSession
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return ErrPayloadBrokerHostSession
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	publication, err := s.publisher.Publish(ctx, s.sessionID)
	if err != nil {
		return errors.Join(ErrPayloadBrokerHostSession, err)
	}
	if publication.HostSessionID != s.sessionID || publication.PublishedRuntime != 0 {
		return ErrPayloadBrokerHostSession
	}
	s.started = true
	return nil
}

// HostSessionID returns the session identifier only after its initial
// deny-stale-state publication has completed successfully.
func (s *PayloadBrokerHostSession) HostSessionID() (string, error) {
	if s == nil {
		return "", ErrPayloadBrokerHostSession
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started {
		return "", ErrPayloadBrokerHostSession
	}
	return s.sessionID, nil
}

// ApplyToProvisionRequest injects the active Host session into a trusted
// provisioning request. A pre-populated different session is rejected rather
// than silently overwritten.
func (s *PayloadBrokerHostSession) ApplyToProvisionRequest(request CgroupProvisionRequest) (CgroupProvisionRequest, error) {
	if s == nil {
		return CgroupProvisionRequest{}, ErrPayloadBrokerHostSession
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started || s.sessionID == "" {
		return CgroupProvisionRequest{}, ErrPayloadBrokerHostSession
	}
	if request.HostSessionID != "" && request.HostSessionID != s.sessionID {
		return CgroupProvisionRequest{}, ErrPayloadBrokerSessionMismatch
	}
	request.HostSessionID = s.sessionID
	if err := request.Validate(); err != nil {
		return CgroupProvisionRequest{}, err
	}
	return request, nil
}

// PublishAfterBindingChange refreshes the broker identity snapshot after a
// successful binding state transition. Provisioning publication failures are
// fail-closed for new broker requests; revoked bindings are independently
// rejected by the broker resolver even if the old file snapshot remains.
func (s *PayloadBrokerHostSession) PublishAfterBindingChange(ctx context.Context) error {
	if s == nil || s.publisher == nil || ctx == nil {
		return ErrPayloadBrokerHostSession
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started {
		return ErrPayloadBrokerHostSession
	}
	publication, err := s.publisher.Publish(ctx, s.sessionID)
	if err != nil {
		return errors.Join(ErrPayloadBrokerHostSession, err)
	}
	if publication.HostSessionID != s.sessionID {
		return ErrPayloadBrokerHostSession
	}
	return nil
}
