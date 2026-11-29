package runtimeipc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
)

func testIdentity() RuntimeIdentity {
	return RuntimeIdentity{
		PluginID:       "acme.example",
		PluginVersion:  "1.2.3",
		InstanceID:     "instance-01",
		ArtifactSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
}

func TestMessageRoundTrip(t *testing.T) {
	identity := testIdentity()
	message := Message{
		ProtocolVersion: ProtocolVersion,
		Type:            MessageHello,
		RequestID:       "request-01",
		Identity:        &identity,
		Challenge:       "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
	}
	payload, err := EncodeMessage(message)
	if err != nil {
		t.Fatalf("EncodeMessage() error = %v", err)
	}
	decoded, err := DecodeMessage(payload)
	if err != nil {
		t.Fatalf("DecodeMessage() error = %v", err)
	}
	if decoded.Type != message.Type || decoded.RequestID != message.RequestID ||
		decoded.Identity == nil || *decoded.Identity != identity || decoded.Challenge != message.Challenge {
		t.Fatalf("decoded message mismatch: %#v", decoded)
	}
}

func TestFrameRoundTrip(t *testing.T) {
	payload := []byte("bounded-payload")
	var buffer bytes.Buffer
	if err := WriteFrame(&buffer, payload); err != nil {
		t.Fatalf("WriteFrame() error = %v", err)
	}
	got, err := ReadFrame(&buffer)
	if err != nil {
		t.Fatalf("ReadFrame() error = %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("ReadFrame() = %q, want %q", got, payload)
	}
}

func TestReadFrameRejectsInvalidLengthsBeforePayloadRead(t *testing.T) {
	tests := []struct {
		name   string
		length uint32
		want   error
	}{
		{name: "zero", length: 0, want: ErrInvalidFrame},
		{name: "too large", length: MaxFrameBytes + 1, want: ErrFrameTooLarge},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var header [4]byte
			binary.BigEndian.PutUint32(header[:], test.length)
			_, err := ReadFrame(bytes.NewReader(header[:]))
			if !errors.Is(err, test.want) {
				t.Fatalf("ReadFrame() error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestWriteFrameRejectsInvalidPayload(t *testing.T) {
	if err := WriteFrame(&bytes.Buffer{}, nil); !errors.Is(err, ErrInvalidFrame) {
		t.Fatalf("empty payload error = %v", err)
	}
	if err := WriteFrame(&bytes.Buffer{}, make([]byte, MaxFrameBytes+1)); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("oversized payload error = %v", err)
	}
}

func TestDecodeMessageRejectsUnknownAndTrailingFields(t *testing.T) {
	tests := []string{
		`{"protocol_version":"1","type":"error","request_id":"r1","error_code":"FAILED","unexpected":true}`,
		`{"protocol_version":"1","type":"error","request_id":"r1","error_code":"FAILED"} {}`,
		`{"protocol_version":"2","type":"error","request_id":"r1","error_code":"FAILED"}`,
	}
	for _, payload := range tests {
		if _, err := DecodeMessage([]byte(payload)); err == nil {
			t.Fatalf("DecodeMessage(%s) unexpectedly succeeded", payload)
		}
	}
}

func TestDecodeMessageRejectsInvalidAndOversizedPayload(t *testing.T) {
	if _, err := DecodeMessage([]byte("{")); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("invalid JSON error = %v", err)
	}
	if _, err := DecodeMessage(make([]byte, MaxFrameBytes+1)); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("oversized JSON error = %v", err)
	}
}

func TestDecodeMessageRejectsDuplicateKeysAndExcessiveDepth(t *testing.T) {
	duplicate := `{"protocol_version":"1","type":"error","request_id":"r1","error_code":"FAILED","error_code":"OTHER"}`
	if _, err := DecodeMessage([]byte(duplicate)); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("duplicate key error = %v", err)
	}
	nestedDuplicate := `{"protocol_version":"1","type":"hello","request_id":"r1","identity":{"plugin_id":"a","plugin_id":"b","plugin_version":"1.0.0","instance_id":"i","artifact_sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},"challenge":"abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"}`
	if _, err := DecodeMessage([]byte(nestedDuplicate)); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("nested duplicate key error = %v", err)
	}
	deep := `{"protocol_version":"1","type":"error","request_id":"r1","error_code":"FAILED","extra":` + strings.Repeat("[", maxJSONDepth+1) + "0" + strings.Repeat("]", maxJSONDepth+1) + "}"
	if _, err := DecodeMessage([]byte(deep)); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("excessive depth error = %v", err)
	}
}

func TestDecodeMessageRejectsInvalidUTF8(t *testing.T) {
	payload := []byte(`{"protocol_version":"1","type":"error","request_id":"r1","error_code":"FAILED","x":"`)
	payload = append(payload, 0xff)
	payload = append(payload, []byte(`"}`)...)
	if _, err := DecodeMessage(payload); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("invalid UTF-8 error = %v", err)
	}
}

func TestValidateReadyRequiresExactIdentityAndChallenge(t *testing.T) {
	identity := testIdentity()
	hello := Message{
		ProtocolVersion: ProtocolVersion,
		Type:            MessageHello,
		RequestID:       "r1",
		Identity:        &identity,
		Challenge:       "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
	}
	ready := hello
	ready.Type = MessageReady
	if err := ValidateReady(hello, ready); err != nil {
		t.Fatalf("ValidateReady() error = %v", err)
	}
	ready.Challenge = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456780"
	if !errors.Is(ValidateReady(hello, ready), ErrHandshakeMismatch) {
		t.Fatal("ValidateReady() accepted a mismatched challenge")
	}
	ready = hello
	ready.Type = MessageReady
	other := identity
	other.PluginVersion = "1.2.4"
	ready.Identity = &other
	if !errors.Is(ValidateReady(hello, ready), ErrHandshakeMismatch) {
		t.Fatal("ValidateReady() accepted a mismatched runtime identity")
	}
}

func TestNewChallengeProducesBoundedHex(t *testing.T) {
	first, err := NewChallenge()
	if err != nil {
		t.Fatalf("NewChallenge() error = %v", err)
	}
	second, err := NewChallenge()
	if err != nil {
		t.Fatalf("NewChallenge() second error = %v", err)
	}
	if len(first) != 64 || len(second) != 64 || first == second {
		t.Fatalf("unexpected challenges: %q %q", first, second)
	}
}

type shortWriter struct {
	buffer bytes.Buffer
}

func (w *shortWriter) Write(data []byte) (int, error) {
	if len(data) > 1 {
		data = data[:1]
	}
	return w.buffer.Write(data)
}

func TestWriteFrameHandlesShortWrites(t *testing.T) {
	writer := &shortWriter{}
	if err := WriteFrame(writer, []byte("abc")); err != nil {
		t.Fatalf("WriteFrame() error = %v", err)
	}
	payload, err := ReadFrame(&writer.buffer)
	if err != nil {
		t.Fatalf("ReadFrame() error = %v", err)
	}
	if string(payload) != "abc" {
		t.Fatalf("payload = %q", payload)
	}
}

type zeroWriter struct{}

func (zeroWriter) Write([]byte) (int, error) { return 0, nil }

func TestWriteFrameRejectsZeroProgressWriter(t *testing.T) {
	if err := WriteFrame(zeroWriter{}, []byte("x")); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("WriteFrame() error = %v, want io.ErrShortWrite", err)
	}
}
