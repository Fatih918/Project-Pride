package bootstrapprotocol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func handshakeTestEvidence() HandshakeEvidence {
	return HandshakeEvidence{
		RuntimeIdentity: RuntimeIdentity{
			PluginID:       "acme.example",
			PluginVersion:  "1.2.3",
			InstanceID:     "instance-01",
			ArtifactSHA256: strings.Repeat("b", 64),
		},
		AttachmentGeneration:        7,
		ConfigurationSchemaVersion: "1.0.0",
		ConfigurationDigest:        strings.Repeat("d", 64),
		BootstrapVersion:           "2.0.0",
		BootstrapSHA256:            strings.Repeat("e", 64),
	}
}

func TestBootstrapHandshakeRequiresDormantPayloadAbsentPrecondition(t *testing.T) {
	evidence := handshakeTestEvidence()
	for _, test := range []struct {
		name           string
		state          State
		payloadPresent bool
	}{
		{name: "active state", state: StateActive},
		{name: "payload present", state: StateDormant, payloadPresent: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := NewBootstrapHandshake(evidence, test.state, test.payloadPresent); !errors.Is(err, ErrHandshakeRejected) {
				t.Fatalf("NewBootstrapHandshake() error = %v, want ErrHandshakeRejected", err)
			}
		})
	}
}

func TestHandshakeCompletesOnlyAfterSessionBinding(t *testing.T) {
	evidence := handshakeTestEvidence()
	challenge := strings.Repeat("c", 64)
	sessionID := strings.Repeat("a", 64)

	host, err := NewHostHandshake(evidence, challenge, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := NewBootstrapHandshake(evidence, StateDormant, false)
	if err != nil {
		t.Fatal(err)
	}

	hostHello, err := host.Start("host-hello-01")
	if err != nil {
		t.Fatal(err)
	}
	if hostHello.Type != HostHello || hostHello.Sequence != 1 || hostHello.SessionID != "" {
		t.Fatalf("unexpected host hello: %+v", hostHello)
	}

	bootstrapHello, err := bootstrap.AcceptHostHello(hostHello, "bootstrap-hello-01")
	if err != nil {
		t.Fatal(err)
	}
	if bootstrapHello.Type != BootstrapHello || bootstrapHello.Sequence != 1 || bootstrapHello.SessionID != "" {
		t.Fatalf("unexpected bootstrap hello: %+v", bootstrapHello)
	}
	if host.Established() || bootstrap.Established() {
		t.Fatal("session established before binding exchange")
	}

	statusRequest, err := host.AcceptBootstrapHello(bootstrapHello, "status-request-01")
	if err != nil {
		t.Fatal(err)
	}
	if statusRequest.Type != StatusRequest || statusRequest.Sequence != 2 || statusRequest.SessionID != sessionID {
		t.Fatalf("unexpected binding request: %+v", statusRequest)
	}

	statusResponse, err := bootstrap.AcceptSessionBinding(statusRequest, "status-response-01")
	if err != nil {
		t.Fatal(err)
	}
	if statusResponse.Type != StatusResponse || statusResponse.Sequence != 2 || statusResponse.SessionID != sessionID {
		t.Fatalf("unexpected binding response: %+v", statusResponse)
	}
	if err := host.AcceptStatusResponse(statusResponse); err != nil {
		t.Fatal(err)
	}
	if !host.Established() || !bootstrap.Established() {
		t.Fatal("both peers should establish the session after binding confirmation")
	}
}

func TestHostHandshakeRejectsBootstrapEvidenceMismatch(t *testing.T) {
	evidence := handshakeTestEvidence()
	host, err := NewHostHandshake(evidence, strings.Repeat("c", 64), strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.Start("host-hello-01"); err != nil {
		t.Fatal(err)
	}

	body := BootstrapHelloBody{
		ChallengeEcho:              strings.Repeat("c", 64),
		ConfigurationSchemaVersion: evidence.ConfigurationSchemaVersion,
		ConfigurationDigest:        strings.Repeat("f", 64),
		BootstrapVersion:           evidence.BootstrapVersion,
		BootstrapSHA256:            evidence.BootstrapSHA256,
		State:                      StateDormant,
	}
	raw, _ := json.Marshal(body)
	message := Envelope{
		ProtocolVersion:      ProtocolVersion,
		Type:                 BootstrapHello,
		MessageID:            "bootstrap-hello-01",
		Sequence:             1,
		RuntimeIdentity:      evidence.RuntimeIdentity,
		AttachmentGeneration: evidence.AttachmentGeneration,
		Body:                 raw,
	}
	if _, err := host.AcceptBootstrapHello(message, "status-request-01"); !errors.Is(err, ErrHandshakeRejected) {
		t.Fatalf("AcceptBootstrapHello() error = %v, want ErrHandshakeRejected", err)
	}
	if host.Established() {
		t.Fatal("host established a session with mismatched evidence")
	}
}

func TestHostHandshakeRejectsWrongChallengeEcho(t *testing.T) {
	evidence := handshakeTestEvidence()
	host, err := NewHostHandshake(evidence, strings.Repeat("c", 64), strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.Start("host-hello-01"); err != nil {
		t.Fatal(err)
	}
	// Construct a valid BootstrapHello with a challenge from another connection.
	message, err := newHandshakeEnvelope(BootstrapHello, "bootstrap-hello-01", 1, "", evidence, BootstrapHelloBody{
		ChallengeEcho:              strings.Repeat("f", 64),
		ConfigurationSchemaVersion: evidence.ConfigurationSchemaVersion,
		ConfigurationDigest:        evidence.ConfigurationDigest,
		BootstrapVersion:           evidence.BootstrapVersion,
		BootstrapSHA256:            evidence.BootstrapSHA256,
		State:                      StateDormant,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.AcceptBootstrapHello(message, "status-request-01"); !errors.Is(err, ErrHandshakeRejected) {
		t.Fatalf("AcceptBootstrapHello() error = %v, want ErrHandshakeRejected", err)
	}
}

func TestBootstrapHandshakeRejectsInvalidSessionBinding(t *testing.T) {
	evidence := handshakeTestEvidence()
	bootstrap, err := NewBootstrapHandshake(evidence, StateDormant, false)
	if err != nil {
		t.Fatal(err)
	}
	host, err := NewHostHandshake(evidence, strings.Repeat("c", 64), strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	hostHello, err := host.Start("host-hello-01")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bootstrap.AcceptHostHello(hostHello, "bootstrap-hello-01"); err != nil {
		t.Fatal(err)
	}

	badRequest, err := newHandshakeEnvelope(StatusRequest, "status-request-01", 3, strings.Repeat("a", 64), evidence, StatusRequestBody{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bootstrap.AcceptSessionBinding(badRequest, "status-response-01"); !errors.Is(err, ErrHandshakeRejected) {
		t.Fatalf("AcceptSessionBinding() error = %v, want ErrHandshakeRejected", err)
	}
	if bootstrap.Established() {
		t.Fatal("bootstrap established a session from an out-of-order request")
	}
}

func TestHandshakeRejectsReuseAndInvalidIdentifiers(t *testing.T) {
	evidence := handshakeTestEvidence()
	if _, err := NewHostHandshake(evidence, "invalid", strings.Repeat("a", 64)); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("NewHostHandshake() error = %v, want ErrInvalidMessage", err)
	}

	host, err := NewHostHandshake(evidence, strings.Repeat("c", 64), strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.Start("host-hello-01"); err != nil {
		t.Fatal(err)
	}
	if _, err := host.Start("host-hello-02"); !errors.Is(err, ErrHandshakeState) {
		t.Fatalf("second Start() error = %v, want ErrHandshakeState", err)
	}
}
