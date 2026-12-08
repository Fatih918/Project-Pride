//go:build linux

package linux

import (
	"context"
	"errors"
	"testing"
)

type hostSessionPublisherFake struct {
	calls []string
	fail  error
	count int
}

func (p *hostSessionPublisherFake) Publish(_ context.Context, sessionID string) (PayloadBrokerHostStatePublication, error) {
	p.calls = append(p.calls, sessionID)
	if p.fail != nil {
		return PayloadBrokerHostStatePublication{}, p.fail
	}
	return PayloadBrokerHostStatePublication{HostSessionID: sessionID, PublishedRuntime: p.count}, nil
}

func TestPayloadBrokerHostSessionPublishesFreshSessionBeforeExposingID(t *testing.T) {
	publisher := &hostSessionPublisherFake{}
	session, err := NewPayloadBrokerHostSession(publisher)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.HostSessionID(); !errors.Is(err, ErrPayloadBrokerHostSession) {
		t.Fatalf("HostSessionID before Start error=%v", err)
	}
	if err := session.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	id, err := session.HostSessionID()
	if err != nil || len(id) != 67 || id[:3] != "hs_" {
		t.Fatalf("HostSessionID=(%q,%v)", id, err)
	}
	if len(publisher.calls) != 1 || publisher.calls[0] != id {
		t.Fatalf("initial publication calls=%v", publisher.calls)
	}
	if err := session.Start(context.Background()); !errors.Is(err, ErrPayloadBrokerHostSession) {
		t.Fatalf("second Start error=%v, want fail closed", err)
	}
}

func TestPayloadBrokerHostSessionDoesNotStartWhenInitialPublicationFails(t *testing.T) {
	publisher := &hostSessionPublisherFake{fail: errors.New("filesystem unavailable")}
	session, err := NewPayloadBrokerHostSession(publisher)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Start(context.Background()); !errors.Is(err, ErrPayloadBrokerHostSession) {
		t.Fatalf("Start error=%v", err)
	}
	if _, err := session.HostSessionID(); !errors.Is(err, ErrPayloadBrokerHostSession) {
		t.Fatalf("HostSessionID after failed Start error=%v", err)
	}
	publisher.fail = nil
	if err := session.Start(context.Background()); err != nil {
		t.Fatalf("retry Start error=%v", err)
	}
}

func TestPayloadBrokerHostSessionInjectsExactSessionIntoProvisionRequest(t *testing.T) {
	publisher := &hostSessionPublisherFake{}
	session, err := NewPayloadBrokerHostSession(publisher)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	request := validProvisionRequest()
	request.HostSessionID = ""
	got, err := session.ApplyToProvisionRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := session.HostSessionID()
	if got.HostSessionID != id {
		t.Fatalf("request HostSessionID=%q want %q", got.HostSessionID, id)
	}
}

func TestPayloadBrokerHostSessionRejectsCallerSuppliedDifferentSession(t *testing.T) {
	session, err := NewPayloadBrokerHostSession(&hostSessionPublisherFake{})
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	request := validProvisionRequest()
	request.HostSessionID = "caller-controlled-session"
	if _, err := session.ApplyToProvisionRequest(request); !errors.Is(err, ErrPayloadBrokerSessionMismatch) {
		t.Fatalf("ApplyToProvisionRequest error=%v", err)
	}
}

func TestPayloadBrokerHostSessionRefreshesAfterBindingTransition(t *testing.T) {
	publisher := &hostSessionPublisherFake{}
	session, err := NewPayloadBrokerHostSession(publisher)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := session.PublishAfterBindingChange(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(publisher.calls) != 2 || publisher.calls[0] != publisher.calls[1] {
		t.Fatalf("publication calls=%v; want same session published twice", publisher.calls)
	}
	publisher.fail = errors.New("database unavailable")
	if err := session.PublishAfterBindingChange(context.Background()); !errors.Is(err, ErrPayloadBrokerHostSession) {
		t.Fatalf("failed refresh error=%v", err)
	}
}

func TestPayloadBrokerHostSessionRejectsRefreshBeforeStart(t *testing.T) {
	session, err := NewPayloadBrokerHostSession(&hostSessionPublisherFake{})
	if err != nil {
		t.Fatal(err)
	}
	if err := session.PublishAfterBindingChange(context.Background()); !errors.Is(err, ErrPayloadBrokerHostSession) {
		t.Fatalf("refresh error=%v", err)
	}
}
