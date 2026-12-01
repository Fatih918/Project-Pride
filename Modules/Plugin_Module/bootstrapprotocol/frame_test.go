package bootstrapprotocol

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func framingTestEnvelope() Envelope {
	return Envelope{
		ProtocolVersion:      ProtocolVersion,
		Type:                 HostHello,
		MessageID:            "message-01",
		Sequence:             1,
		SessionID:            "",
		RuntimeIdentity: RuntimeIdentity{
			PluginID:       "acme.example",
			PluginVersion:  "1.2.3",
			InstanceID:     "instance-01",
			ArtifactSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		},
		AttachmentGeneration: 1,
		OperationID:          nil,
		Body:                 []byte(`{"challenge":"abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"}`),
	}
}

func TestBootstrapFrameRoundTrip(t *testing.T) {
	payload := []byte("bounded-bootstrap-payload")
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

func TestBootstrapFrameAcceptsMaximumPayload(t *testing.T) {
	payload := bytes.Repeat([]byte("x"), MaxFrameBytes)
	var buffer bytes.Buffer
	if err := WriteFrame(&buffer, payload); err != nil {
		t.Fatalf("WriteFrame(max) error = %v", err)
	}
	got, err := ReadFrame(&buffer)
	if err != nil {
		t.Fatalf("ReadFrame(max) error = %v", err)
	}
	if len(got) != MaxFrameBytes || !bytes.Equal(got, payload) {
		t.Fatalf("ReadFrame(max) returned %d bytes or changed payload", len(got))
	}
}

func TestBootstrapReadFrameRejectsInvalidLengthsBeforePayloadRead(t *testing.T) {
	tests := []struct {
		name   string
		length uint32
		want   error
	}{
		{name: "zero", length: 0, want: ErrInvalidFrame},
		{name: "oversized", length: MaxFrameBytes + 1, want: ErrFrameTooLarge},
		{name: "maximum plus one", length: ^uint32(0), want: ErrFrameTooLarge},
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

func TestBootstrapWriteFrameRejectsInvalidPayloadWithoutWriting(t *testing.T) {
	for _, test := range []struct {
		name    string
		payload []byte
		want    error
	}{
		{name: "empty", payload: nil, want: ErrInvalidFrame},
		{name: "oversized", payload: make([]byte, MaxFrameBytes+1), want: ErrFrameTooLarge},
	} {
		t.Run(test.name, func(t *testing.T) {
			var buffer bytes.Buffer
			if err := WriteFrame(&buffer, test.payload); !errors.Is(err, test.want) {
				t.Fatalf("WriteFrame() error = %v, want %v", err, test.want)
			}
			if buffer.Len() != 0 {
				t.Fatalf("WriteFrame() wrote %d bytes for rejected payload", buffer.Len())
			}
		})
	}
}

func TestBootstrapReadFrameRejectsTruncatedHeaderAndPayload(t *testing.T) {
	tests := []struct {
		name  string
		input []byte
	}{
		{name: "truncated header", input: []byte{0, 0, 0}},
		{name: "truncated payload", input: []byte{0, 0, 0, 3, 'a', 'b'}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := ReadFrame(bytes.NewReader(test.input)); !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("ReadFrame() error = %v, want io.ErrUnexpectedEOF", err)
			}
		})
	}
}

func TestBootstrapFrameHandlesPartialReadsAndWrites(t *testing.T) {
	payload := []byte("partial-io")
	writer := &bootstrapShortWriter{}
	if err := WriteFrame(writer, payload); err != nil {
		t.Fatalf("WriteFrame() error = %v", err)
	}
	reader := &bootstrapShortReader{reader: bytes.NewReader(writer.buffer.Bytes())}
	got, err := ReadFrame(reader)
	if err != nil {
		t.Fatalf("ReadFrame() error = %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("ReadFrame() = %q, want %q", got, payload)
	}
}

func TestBootstrapWriteFrameRejectsZeroProgressWriter(t *testing.T) {
	if err := WriteFrame(bootstrapZeroWriter{}, []byte("x")); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("WriteFrame() error = %v, want io.ErrShortWrite", err)
	}
}

func TestBootstrapFrameRejectsNilReaderAndWriter(t *testing.T) {
	if _, err := ReadFrame(nil); !errors.Is(err, ErrInvalidFrame) {
		t.Fatalf("ReadFrame(nil) error = %v", err)
	}
	if err := WriteFrame(nil, []byte("x")); !errors.Is(err, ErrInvalidFrame) {
		t.Fatalf("WriteFrame(nil) error = %v", err)
	}
}

func TestBootstrapMessageRoundTrip(t *testing.T) {
	message := framingTestEnvelope()
	var buffer bytes.Buffer
	if err := WriteMessage(&buffer, message); err != nil {
		t.Fatalf("WriteMessage() error = %v", err)
	}
	got, err := ReadMessage(&buffer)
	if err != nil {
		t.Fatalf("ReadMessage() error = %v", err)
	}
	if got.Type != message.Type || got.MessageID != message.MessageID ||
		got.RuntimeIdentity != message.RuntimeIdentity || got.Sequence != message.Sequence {
		t.Fatalf("ReadMessage() = %#v, want %#v", got, message)
	}
}

func TestBootstrapEncodeRejectsInvalidEnvelope(t *testing.T) {
	message := framingTestEnvelope()
	message.Sequence = 0
	if _, err := Encode(message); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("Encode(invalid) error = %v, want ErrInvalidMessage", err)
	}
}

func TestBootstrapReadMessageRejectsInvalidJSONEnvelope(t *testing.T) {
	var buffer bytes.Buffer
	if err := WriteFrame(&buffer, []byte(`{"protocol_version":2,"type":"host_hello"}`)); err != nil {
		t.Fatalf("WriteFrame() error = %v", err)
	}
	if _, err := ReadMessage(&buffer); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("ReadMessage() error = %v, want ErrInvalidMessage", err)
	}
}

type bootstrapShortWriter struct {
	buffer bytes.Buffer
}

func (w *bootstrapShortWriter) Write(data []byte) (int, error) {
	if len(data) > 1 {
		data = data[:1]
	}
	return w.buffer.Write(data)
}

type bootstrapShortReader struct {
	reader io.Reader
}

func (r *bootstrapShortReader) Read(data []byte) (int, error) {
	if len(data) > 1 {
		data = data[:1]
	}
	return r.reader.Read(data)
}

type bootstrapZeroWriter struct{}

func (bootstrapZeroWriter) Write([]byte) (int, error) { return 0, nil }
