package runtimeipc

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	ProtocolVersion = "1"
	MaxFrameBytes   = 64 * 1024
	MaxRequestID    = 128
)

var (
	ErrInvalidFrame      = errors.New("invalid runtime IPC frame")
	ErrFrameTooLarge     = errors.New("runtime IPC frame exceeds limit")
	ErrInvalidMessage    = errors.New("invalid runtime IPC message")
	ErrProtocolMismatch  = errors.New("runtime IPC protocol version mismatch")
	ErrHandshakeMismatch = errors.New("runtime IPC handshake identity mismatch")
	requestIDPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	errorCodePattern     = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	sha256Pattern        = regexp.MustCompile(`^[0-9a-f]{64}$`)
	challengePattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type MessageType string

const (
	MessageHello        MessageType = "hello"
	MessageReady        MessageType = "ready"
	MessageHealthCheck  MessageType = "health_check"
	MessageHealthStatus MessageType = "health_status"
	MessageShutdown     MessageType = "shutdown"
	MessageShutdownAck  MessageType = "shutdown_ack"
	MessageError        MessageType = "error"
)

type RuntimeIdentity struct {
	PluginID       string `json:"plugin_id"`
	PluginVersion  string `json:"plugin_version"`
	InstanceID     string `json:"instance_id"`
	ArtifactSHA256 string `json:"artifact_sha256"`
}

func (i RuntimeIdentity) Validate() error {
	if strings.TrimSpace(i.PluginID) == "" || len(i.PluginID) > 256 || !utf8.ValidString(i.PluginID) ||
		strings.TrimSpace(i.PluginVersion) == "" || len(i.PluginVersion) > 128 || !utf8.ValidString(i.PluginVersion) ||
		strings.TrimSpace(i.InstanceID) == "" || len(i.InstanceID) > 128 || !utf8.ValidString(i.InstanceID) ||
		!sha256Pattern.MatchString(i.ArtifactSHA256) {
		return ErrInvalidMessage
	}
	return nil
}

type Message struct {
	ProtocolVersion string           `json:"protocol_version"`
	Type            MessageType      `json:"type"`
	RequestID       string           `json:"request_id"`
	Identity        *RuntimeIdentity `json:"identity,omitempty"`
	Challenge       string           `json:"challenge,omitempty"`
	Health          string           `json:"health,omitempty"`
	ErrorCode       string           `json:"error_code,omitempty"`
}

func (m Message) Validate() error {
	if m.ProtocolVersion != ProtocolVersion {
		return ErrProtocolMismatch
	}
	if !requestIDPattern.MatchString(m.RequestID) || len(m.RequestID) > MaxRequestID {
		return ErrInvalidMessage
	}
	switch m.Type {
	case MessageHello, MessageReady:
		if m.Identity == nil || m.Identity.Validate() != nil || !challengePattern.MatchString(m.Challenge) ||
			m.Health != "" || m.ErrorCode != "" {
			return ErrInvalidMessage
		}
	case MessageHealthCheck, MessageShutdown, MessageShutdownAck:
		if m.Identity == nil || m.Identity.Validate() != nil ||
			m.Challenge != "" || m.Health != "" || m.ErrorCode != "" {
			return ErrInvalidMessage
		}
	case MessageHealthStatus:
		if m.Identity == nil || m.Identity.Validate() != nil ||
			m.Challenge != "" || (m.Health != "ready" && m.Health != "not_ready") || m.ErrorCode != "" {
			return ErrInvalidMessage
		}
	case MessageError:
		if m.Identity != nil || m.Challenge != "" || m.Health != "" || !errorCodePattern.MatchString(m.ErrorCode) {
			return ErrInvalidMessage
		}
	default:
		return ErrInvalidMessage
	}
	return nil
}

// NewChallenge creates a per-launch freshness challenge. It is not a bearer
// credential and does not replace operating-system peer authentication.
func NewChallenge() (string, error) {
	var value [32]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("generate runtime IPC challenge: %w", err)
	}
	return hex.EncodeToString(value[:]), nil
}

func ValidateReady(hello, ready Message) error {
	if err := hello.Validate(); err != nil || hello.Type != MessageHello {
		return ErrInvalidMessage
	}
	if err := ready.Validate(); err != nil || ready.Type != MessageReady {
		return ErrInvalidMessage
	}
	if hello.RequestID != ready.RequestID || hello.Identity == nil || ready.Identity == nil ||
		*hello.Identity != *ready.Identity ||
		subtle.ConstantTimeCompare([]byte(hello.Challenge), []byte(ready.Challenge)) != 1 {
		return ErrHandshakeMismatch
	}
	return nil
}

// EncodeMessage validates and encodes one bounded JSON protocol message.
func EncodeMessage(message Message) ([]byte, error) {
	if err := message.Validate(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(message)
	if err != nil {
		return nil, fmt.Errorf("%w: encode JSON: %v", ErrInvalidMessage, err)
	}
	if len(payload) == 0 || len(payload) > MaxFrameBytes {
		return nil, ErrFrameTooLarge
	}
	return payload, nil
}

// DecodeMessage rejects unknown fields, trailing JSON values, invalid UTF-8,
// and any payload larger than the protocol frame limit.
func DecodeMessage(payload []byte) (Message, error) {
	var message Message
	if len(payload) == 0 {
		return message, ErrInvalidFrame
	}
	if len(payload) > MaxFrameBytes {
		return message, ErrFrameTooLarge
	}
	if !utf8.Valid(payload) || !json.Valid(payload) {
		return message, ErrInvalidMessage
	}
	if err := validateJSONStructure(payload); err != nil {
		return message, err
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&message); err != nil {
		return Message{}, fmt.Errorf("%w: decode JSON: %v", ErrInvalidMessage, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return Message{}, ErrInvalidMessage
	}
	if err := message.Validate(); err != nil {
		return Message{}, err
	}
	return message, nil
}

// WriteFrame writes a uint32 big-endian length prefix followed by payload.
// It never writes an empty or oversized frame.
func WriteFrame(writer io.Writer, payload []byte) error {
	if writer == nil || len(payload) == 0 {
		return ErrInvalidFrame
	}
	if len(payload) > MaxFrameBytes {
		return ErrFrameTooLarge
	}
	var header [4]byte
	size := uint32(len(payload))
	header[0] = byte(size >> 24)
	header[1] = byte(size >> 16)
	header[2] = byte(size >> 8)
	header[3] = byte(size)
	if err := writeFull(writer, header[:]); err != nil {
		return fmt.Errorf("write runtime IPC frame header: %w", err)
	}
	if err := writeFull(writer, payload); err != nil {
		return fmt.Errorf("write runtime IPC frame payload: %w", err)
	}
	return nil
}

// ReadFrame validates the declared size before allocating the payload buffer.
// WriteMessage validates, encodes, and writes one protocol message.
func WriteMessage(writer io.Writer, message Message) error {
	payload, err := EncodeMessage(message)
	if err != nil {
		return err
	}
	return WriteFrame(writer, payload)
}

// ReadMessage reads one bounded frame and strictly decodes its protocol message.
func ReadMessage(reader io.Reader) (Message, error) {
	payload, err := ReadFrame(reader)
	if err != nil {
		return Message{}, err
	}
	return DecodeMessage(payload)
}

// ReadFrame validates the declared size before allocating the payload buffer.
func ReadFrame(reader io.Reader) ([]byte, error) {
	if reader == nil {
		return nil, ErrInvalidFrame
	}
	var header [4]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return nil, fmt.Errorf("read runtime IPC frame header: %w", err)
	}
	size := uint32(header[0])<<24 | uint32(header[1])<<16 | uint32(header[2])<<8 | uint32(header[3])
	if size == 0 {
		return nil, ErrInvalidFrame
	}
	if size > MaxFrameBytes {
		return nil, ErrFrameTooLarge
	}
	payload := make([]byte, int(size))
	if _, err := io.ReadFull(reader, payload); err != nil {
		return nil, fmt.Errorf("read runtime IPC frame payload: %w", err)
	}
	return payload, nil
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
