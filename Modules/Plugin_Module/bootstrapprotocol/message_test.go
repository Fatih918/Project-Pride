package bootstrapprotocol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func testEnvelope(t MessageType, body any) Envelope {
	raw, _ := json.Marshal(body)
	op := (*string)(nil)
	if t == Activate || t == Deactivate || t == OperationAck || t == Shutdown || t == ShutdownAck {
		value := "operation-01"
		op = &value
	}
	session := strings.Repeat("a", 64)
	if t == HostHello || t == BootstrapHello {
		session = ""
	}
	return Envelope{
		ProtocolVersion: ProtocolVersion,
		Type:            t,
		MessageID:       "message-01",
		Sequence:        1,
		SessionID:       session,
		RuntimeIdentity: RuntimeIdentity{
			PluginID:       "acme.example",
			PluginVersion:  "1.2.3",
			InstanceID:     "instance-01",
			ArtifactSHA256: strings.Repeat("b", 64),
		},
		AttachmentGeneration: 1,
		OperationID:          op,
		Body:                 raw,
	}
}

func TestDecodeAcceptsValidMessageVariants(t *testing.T) {
	tests := []struct {
		name    string
		message Envelope
	}{
		{"host hello", testEnvelope(HostHello, HostHelloBody{Challenge: strings.Repeat("c", 64)})},
		{"bootstrap hello", testEnvelope(BootstrapHello, BootstrapHelloBody{
			ChallengeEcho: strings.Repeat("c", 64), ConfigurationSchemaVersion: "1.0.0",
			ConfigurationDigest: strings.Repeat("d", 64), BootstrapVersion: "1.0.0",
			BootstrapSHA256: strings.Repeat("e", 64), State: StateDormant,
		})},
		{"status request", testEnvelope(StatusRequest, StatusRequestBody{})},
		{"status response", testEnvelope(StatusResponse, StatusResponseBody{State: StateDormant, PayloadObservation: PayloadAbsent})},
		{"activate", testEnvelope(Activate, ActivateBody{ExpectedConfigurationDigest: strings.Repeat("d", 64), ExpectedPayloadSHA256: strings.Repeat("e", 64)})},
		{"deactivate", testEnvelope(Deactivate, DeactivateBody{Reason: "host_request"})},
		{"operation ack", testEnvelope(OperationAck, OperationAckBody{Operation: "activate", Result: "accepted", State: StateActivating, PayloadObservation: PayloadAbsent})},
		{"heartbeat", testEnvelope(Heartbeat, HeartbeatBody{State: StateDormant, PayloadObservation: PayloadAbsent})},
		{"shutdown", testEnvelope(Shutdown, ShutdownBody{})},
		{"shutdown ack", testEnvelope(ShutdownAck, ShutdownAckBody{Result: "accepted"})},
		{"error", testEnvelope(Error, ErrorBody{Code: "BOOTSTRAP_FAILED", Fatal: true})},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			payload, err := json.Marshal(test.message)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Decode(payload); err != nil {
				t.Fatalf("Decode() error = %v", err)
			}
		})
	}
}

func TestDecodeRejectsInvalidEnvelopeAndBody(t *testing.T) {
	valid := testEnvelope(HostHello, HostHelloBody{Challenge: strings.Repeat("c", 64)})
	payload, _ := json.Marshal(valid)
	tests := []struct {
		name    string
		payload []byte
	}{
		{"empty", nil},
		{"non-object", []byte("null")},
		{"missing required envelope field", []byte(strings.Replace(string(payload), `"attachment_generation":1,`, "", 1))},
		{"unknown envelope field", []byte(strings.TrimSuffix(string(payload), "}") + `, "extra": true}`)},
		{"duplicate envelope field", []byte(strings.Replace(string(payload), `"sequence":1`, `"sequence":1,"sequence":2`, 1))},
		{"unknown body field", []byte(strings.Replace(string(payload), `"challenge":"`, `"unexpected":true,"challenge":"`, 1))},
		{"duplicate body field", []byte(strings.Replace(string(payload), `"challenge":"`+strings.Repeat("c", 64), `"challenge":"`+strings.Repeat("c", 64)+`","challenge":"`+strings.Repeat("c", 64), 1))},
		{"body is null", []byte(strings.Replace(string(payload), string(valid.Body), "null", 1))},
		{"missing required body field", []byte(strings.Replace(string(payload), `"challenge":"`+strings.Repeat("c", 64), `"unused":"x"`, 1))},
		{"wrong protocol", []byte(strings.Replace(string(payload), `"protocol_version":2`, `"protocol_version":1`, 1))},
		{"invalid sequence", []byte(strings.Replace(string(payload), `"sequence":1`, `"sequence":0`, 1))},
		{"invalid session", []byte(strings.Replace(string(payload), `"session_id":""`, `"session_id":"stale"`, 1))},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := Decode(test.payload); err == nil {
				t.Fatalf("Decode(%s) unexpectedly succeeded", test.payload)
			}
		})
	}
}


func TestDecodeRequiresEmptySessionDuringHandshake(t *testing.T) {
	message := testEnvelope(BootstrapHello, BootstrapHelloBody{
		ChallengeEcho: strings.Repeat("c", 64), ConfigurationSchemaVersion: "1.0.0",
		ConfigurationDigest: strings.Repeat("d", 64), BootstrapVersion: "1.0.0",
		BootstrapSHA256: strings.Repeat("e", 64), State: StateDormant,
	})
	message.SessionID = strings.Repeat("a", 64)
	payload, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(payload); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("Decode() error = %v, want ErrInvalidMessage", err)
	}
}

func TestDecodeRejectsWhitespaceOnlyEnvelopeWithoutPanicking(t *testing.T) {
	for _, payload := range [][]byte{[]byte(" "), []byte("\n\t")} {
		if _, err := Decode(payload); !errors.Is(err, ErrInvalidMessage) {
			t.Fatalf("Decode(%q) error = %v, want ErrInvalidMessage", payload, err)
		}
	}
}

func TestDecodeBodyRejectsWhitespaceOnlyInputWithoutPanicking(t *testing.T) {
	if err := decodeBody([]byte(" \n\t"), &HostHelloBody{}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("decodeBody() error = %v, want ErrInvalidMessage", err)
	}
}

func TestDecodeRejectsDuplicateNestedKeysAndInvalidUTF8(t *testing.T) {
	payload := []byte(`{"protocol_version":2,"type":"host_hello","message_id":"m1","sequence":1,"session_id":"","runtime_identity":{"plugin_id":"a","plugin_id":"b","plugin_version":"1","instance_id":"i","artifact_sha256":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},"attachment_generation":1,"operation_id":null,"body":{"challenge":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"}}`)
	if _, err := Decode(payload); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("duplicate key error = %v", err)
	}
	invalid := append([]byte(nil), payload...)
	invalid[len(invalid)-2] = 0xff
	if _, err := Decode(invalid); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("invalid UTF-8 error = %v", err)
	}
}

func TestDigestUsesExactBytes(t *testing.T) {
	if got := Digest([]byte("abc")); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("Digest(abc) = %s", got)
	}
}

func FuzzDecodeNeverPanics(f *testing.F) {
	valid, _ := json.Marshal(testEnvelope(HostHello, HostHelloBody{Challenge: strings.Repeat("c", 64)}))
	f.Add(valid)
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"protocol_version":2}`))
	f.Fuzz(func(t *testing.T, payload []byte) { _, _ = Decode(payload) })
}
