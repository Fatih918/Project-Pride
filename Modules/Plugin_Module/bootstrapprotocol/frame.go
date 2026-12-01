package bootstrapprotocol

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

var (
	ErrInvalidFrame  = errors.New("invalid bootstrap protocol frame")
	ErrFrameTooLarge = errors.New("bootstrap protocol frame exceeds limit")
)

// Encode validates and serializes one complete Bootstrap Control Protocol v2
// envelope. The returned bytes are the JSON payload, without the frame header.
func Encode(message Envelope) ([]byte, error) {
	if err := message.Validate(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(message)
	if err != nil {
		return nil, fmt.Errorf("%w: encode JSON: %v", ErrInvalidMessage, err)
	}
	if len(payload) == 0 {
		return nil, ErrInvalidFrame
	}
	if len(payload) > MaxFrameBytes {
		return nil, ErrFrameTooLarge
	}
	return payload, nil
}

// WriteFrame writes a four-byte unsigned big-endian length followed by payload.
// Empty and oversized payloads are rejected before any bytes are written.
func WriteFrame(writer io.Writer, payload []byte) error {
	if writer == nil || len(payload) == 0 {
		return ErrInvalidFrame
	}
	if len(payload) > MaxFrameBytes {
		return ErrFrameTooLarge
	}

	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(payload)))
	if err := writeFull(writer, header[:]); err != nil {
		return fmt.Errorf("write bootstrap protocol frame header: %w", err)
	}
	if err := writeFull(writer, payload); err != nil {
		return fmt.Errorf("write bootstrap protocol frame payload: %w", err)
	}
	return nil
}

// ReadFrame validates the declared payload length before allocating memory.
// io.ReadFull handles readers that return partial headers or payloads.
func ReadFrame(reader io.Reader) ([]byte, error) {
	if reader == nil {
		return nil, ErrInvalidFrame
	}

	var header [4]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return nil, fmt.Errorf("read bootstrap protocol frame header: %w", err)
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 {
		return nil, ErrInvalidFrame
	}
	if size > MaxFrameBytes {
		return nil, ErrFrameTooLarge
	}

	payload := make([]byte, int(size))
	if _, err := io.ReadFull(reader, payload); err != nil {
		return nil, fmt.Errorf("read bootstrap protocol frame payload: %w", err)
	}
	return payload, nil
}

// WriteMessage validates, encodes, and writes one framed v2 envelope.
func WriteMessage(writer io.Writer, message Envelope) error {
	payload, err := Encode(message)
	if err != nil {
		return err
	}
	return WriteFrame(writer, payload)
}

// ReadMessage reads one bounded frame and strictly decodes its v2 envelope.
func ReadMessage(reader io.Reader) (Envelope, error) {
	payload, err := ReadFrame(reader)
	if err != nil {
		return Envelope{}, err
	}
	message, err := Decode(payload)
	if err != nil {
		return Envelope{}, err
	}
	return message, nil
}

func writeFull(writer io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := writer.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 || n > len(data) {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}
