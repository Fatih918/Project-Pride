package bootstrapprotocol

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	ProtocolVersion     = 2
	MaxFrameBytes       = 65_536
	MaxIdentifierLength = 128
)

var (
	ErrInvalidMessage   = errors.New("invalid bootstrap protocol message")
	ErrProtocolMismatch = errors.New("bootstrap protocol version mismatch")
	identifierPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	hex256Pattern       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	errorCodePattern    = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
)

type MessageType string

const (
	HostHello      MessageType = "host_hello"
	BootstrapHello MessageType = "bootstrap_hello"
	StatusRequest  MessageType = "status_request"
	StatusResponse MessageType = "status_response"
	Activate       MessageType = "activate"
	Deactivate     MessageType = "deactivate"
	OperationAck   MessageType = "operation_ack"
	Heartbeat      MessageType = "heartbeat"
	Shutdown       MessageType = "shutdown"
	ShutdownAck    MessageType = "shutdown_ack"
	Error          MessageType = "error"
)

type State string

const (
	StateStarting     State = "starting"
	StateDormant      State = "dormant"
	StateActivating   State = "activating"
	StateActive       State = "active"
	StateDeactivating State = "deactivating"
	StateStopping     State = "stopping"
	StateStopped      State = "stopped"
	StateUnknown      State = "unknown"
)

type PayloadObservation string

const (
	PayloadAbsent  PayloadObservation = "absent"
	PayloadPresent PayloadObservation = "present"
	PayloadUnknown PayloadObservation = "unknown"
)

type RuntimeIdentity struct {
	PluginID       string `json:"plugin_id"`
	PluginVersion  string `json:"plugin_version"`
	InstanceID     string `json:"instance_id"`
	ArtifactSHA256 string `json:"artifact_sha256"`
}

func (i RuntimeIdentity) Validate() error {
	if !boundedText(i.PluginID, 256) || !boundedText(i.PluginVersion, 128) ||
		!boundedText(i.InstanceID, 128) || !hex256Pattern.MatchString(i.ArtifactSHA256) {
		return ErrInvalidMessage
	}
	return nil
}

type Envelope struct {
	ProtocolVersion      int             `json:"protocol_version"`
	Type                 MessageType     `json:"type"`
	MessageID            string          `json:"message_id"`
	Sequence             uint64          `json:"sequence"`
	SessionID            string          `json:"session_id"`
	RuntimeIdentity      RuntimeIdentity `json:"runtime_identity"`
	AttachmentGeneration uint64          `json:"attachment_generation"`
	OperationID          *string         `json:"operation_id"`
	Body                 json.RawMessage `json:"body"`
}

type HostHelloBody struct {
	Challenge string `json:"challenge"`
}

type BootstrapHelloBody struct {
	ChallengeEcho              string `json:"challenge_echo"`
	ConfigurationSchemaVersion string `json:"configuration_schema_version"`
	ConfigurationDigest        string `json:"configuration_digest"`
	BootstrapVersion           string `json:"bootstrap_version"`
	BootstrapSHA256            string `json:"bootstrap_sha256"`
	State                      State  `json:"state"`
	PayloadPresent             bool   `json:"payload_present"`
}

type StatusRequestBody struct{}

type StatusResponseBody struct {
	State              State              `json:"state"`
	PayloadObservation PayloadObservation `json:"payload_observation"`
	PayloadGeneration  *uint64            `json:"payload_generation"`
	LastOperationID    *string            `json:"last_operation_id"`
}

type ActivateBody struct {
	ExpectedConfigurationDigest string `json:"expected_configuration_digest"`
	ExpectedPayloadSHA256       string `json:"expected_payload_sha256"`
}

type DeactivateBody struct {
	Reason string `json:"reason"`
}

type OperationAckBody struct {
	Operation          string             `json:"operation"`
	Result             string             `json:"result"`
	State              State              `json:"state"`
	PayloadObservation PayloadObservation `json:"payload_observation"`
	ErrorCode          *string            `json:"error_code"`
}

type HeartbeatBody struct {
	State              State              `json:"state"`
	PayloadObservation PayloadObservation `json:"payload_observation"`
	LastOperationID    *string            `json:"last_operation_id"`
}

type ShutdownBody struct{}

type ShutdownAckBody struct {
	Result string `json:"result"`
}

type ErrorBody struct {
	Code  string `json:"code"`
	Fatal bool   `json:"fatal"`
}

// Decode validates one complete UTF-8 JSON envelope and its message-specific body.
// Framing and authenticated session/sequence enforcement are implemented separately.
func Decode(payload []byte) (Envelope, error) {
	var message Envelope
	trimmed := bytes.TrimSpace(payload)
	if len(payload) == 0 || len(payload) > MaxFrameBytes || len(trimmed) == 0 || trimmed[0] != '{' || !utf8.Valid(payload) || !json.Valid(payload) {
		return message, ErrInvalidMessage
	}
	if err := rejectDuplicateKeys(payload); err != nil {
		return message, err
	}
	if err := decodeStrict(payload, &message); err != nil {
		return Envelope{}, err
	}
	if err := message.Validate(); err != nil {
		return Envelope{}, err
	}
	return message, nil
}

func (m Envelope) Validate() error {
	if m.ProtocolVersion != ProtocolVersion {
		return ErrProtocolMismatch
	}
	if !identifierPattern.MatchString(m.MessageID) || m.Sequence == 0 ||
		m.AttachmentGeneration == 0 || m.RuntimeIdentity.Validate() != nil || len(m.Body) == 0 {
		return ErrInvalidMessage
	}
	if m.Type == HostHello || m.Type == BootstrapHello {
		if m.SessionID != "" {
			return ErrInvalidMessage
		}
	} else if !hex256Pattern.MatchString(m.SessionID) {
		return ErrInvalidMessage
	}
	if m.OperationID != nil && !identifierPattern.MatchString(*m.OperationID) {
		return ErrInvalidMessage
	}

	switch m.Type {
	case HostHello:
		if !isNilOperation(m.OperationID) {
			return ErrInvalidMessage
		}
		var body HostHelloBody
		if decodeBody(m.Body, &body) != nil || !hex256Pattern.MatchString(body.Challenge) {
			return ErrInvalidMessage
		}
	case BootstrapHello:
		var body BootstrapHelloBody
		if decodeBody(m.Body, &body) != nil || !hex256Pattern.MatchString(body.ChallengeEcho) ||
			!boundedText(body.ConfigurationSchemaVersion, 64) || !hex256Pattern.MatchString(body.ConfigurationDigest) ||
			!boundedText(body.BootstrapVersion, 128) || !hex256Pattern.MatchString(body.BootstrapSHA256) ||
			body.State != StateDormant || body.PayloadPresent {
			return ErrInvalidMessage
		}
		if !isNilOperation(m.OperationID) {
			return ErrInvalidMessage
		}
	case StatusRequest:
		if !isNilOperation(m.OperationID) || decodeBody(m.Body, &StatusRequestBody{}) != nil {
			return ErrInvalidMessage
		}
	case StatusResponse:
		var body StatusResponseBody
		if decodeBody(m.Body, &body) != nil || !validState(body.State) ||
			!validObservation(body.PayloadObservation) || (body.PayloadGeneration != nil && *body.PayloadGeneration == 0) ||
			!validOptionalID(body.LastOperationID) || !isNilOperation(m.OperationID) {
			return ErrInvalidMessage
		}
	case Activate:
		var body ActivateBody
		if decodeBody(m.Body, &body) != nil || !hex256Pattern.MatchString(body.ExpectedConfigurationDigest) ||
			!hex256Pattern.MatchString(body.ExpectedPayloadSHA256) || !validOperation(m.OperationID) {
			return ErrInvalidMessage
		}
	case Deactivate:
		var body DeactivateBody
		if decodeBody(m.Body, &body) != nil || !validOperation(m.OperationID) ||
			(body.Reason != "host_request" && body.Reason != "host_disconnect" && body.Reason != "lease_expired" && body.Reason != "shutdown") {
			return ErrInvalidMessage
		}
	case OperationAck:
		var body OperationAckBody
		if decodeBody(m.Body, &body) != nil || !validOperation(m.OperationID) ||
			(body.Operation != "activate" && body.Operation != "deactivate") ||
			(body.Result != "accepted" && body.Result != "succeeded" && body.Result != "failed" && body.Result != "unknown") ||
			!validState(body.State) || !validObservation(body.PayloadObservation) ||
			(body.ErrorCode != nil && !errorCodePattern.MatchString(*body.ErrorCode)) {
			return ErrInvalidMessage
		}
	case Heartbeat:
		var body HeartbeatBody
		if decodeBody(m.Body, &body) != nil || !validState(body.State) ||
			!validObservation(body.PayloadObservation) || !validOptionalID(body.LastOperationID) ||
			!isNilOperation(m.OperationID) {
			return ErrInvalidMessage
		}
	case Shutdown:
		if !validOperation(m.OperationID) || decodeBody(m.Body, &ShutdownBody{}) != nil {
			return ErrInvalidMessage
		}
	case ShutdownAck:
		var body ShutdownAckBody
		if decodeBody(m.Body, &body) != nil || !validOperation(m.OperationID) ||
			(body.Result != "accepted" && body.Result != "rejected") {
			return ErrInvalidMessage
		}
	case Error:
		var body ErrorBody
		if decodeBody(m.Body, &body) != nil || !errorCodePattern.MatchString(body.Code) ||
			!isNilOperation(m.OperationID) {
			return ErrInvalidMessage
		}
	default:
		return ErrInvalidMessage
	}
	return nil
}

func decodeBody(raw []byte, target any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(raw) == 0 || len(trimmed) == 0 || trimmed[0] != '{' || !utf8.Valid(raw) || !json.Valid(raw) {
		return ErrInvalidMessage
	}
	if err := rejectDuplicateKeys(raw); err != nil {
		return err
	}
	return decodeStrict(raw, target)
}

func decodeStrict(data []byte, target any) error {
	if err := requireStructFields(data, target); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidMessage, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return ErrInvalidMessage
	}
	return nil
}

func rejectDuplicateKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := walkValue(decoder, 0); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return ErrInvalidMessage
	}
	return nil
}

func walkValue(decoder *json.Decoder, depth int) error {
	if depth > 32 {
		return ErrInvalidMessage
	}
	token, err := decoder.Token()
	if err != nil {
		return ErrInvalidMessage
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]struct{}{}
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return ErrInvalidMessage
			}
			key, ok := keyToken.(string)
			if !ok {
				return ErrInvalidMessage
			}
			if _, exists := seen[key]; exists {
				return ErrInvalidMessage
			}
			seen[key] = struct{}{}
			if err := walkValue(decoder, depth+1); err != nil {
				return err
			}
		}
		if closing, err := decoder.Token(); err != nil || closing != json.Delim('}') {
			return ErrInvalidMessage
		}
	case '[':
		for decoder.More() {
			if err := walkValue(decoder, depth+1); err != nil {
				return err
			}
		}
		if closing, err := decoder.Token(); err != nil || closing != json.Delim(']') {
			return ErrInvalidMessage
		}
	default:
		return ErrInvalidMessage
	}
	return nil
}

func validState(value State) bool {
	switch value {
	case StateStarting, StateDormant, StateActivating, StateActive, StateDeactivating, StateStopping, StateStopped, StateUnknown:
		return true
	default:
		return false
	}
}
func validObservation(value PayloadObservation) bool {
	return value == PayloadAbsent || value == PayloadPresent || value == PayloadUnknown
}
func validOperation(value *string) bool { return value != nil && identifierPattern.MatchString(*value) }
func validOptionalID(value *string) bool {
	return value == nil || identifierPattern.MatchString(*value)
}
func isNilOperation(value *string) bool { return value == nil }
func boundedText(value string, limit int) bool {
	return len(value) > 0 && len(value) <= limit && strings.TrimSpace(value) == value && utf8.ValidString(value)
}

// Digest returns the lowercase SHA-256 digest of the exact supplied bytes.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func requireStructFields(data []byte, target any) error {
	value := reflect.ValueOf(target)
	if value.Kind() != reflect.Pointer || value.IsNil() || value.Elem().Kind() != reflect.Struct {
		return ErrInvalidMessage
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return ErrInvalidMessage
	}
	typeOf := value.Elem().Type()
	for index := 0; index < typeOf.NumField(); index++ {
		name := strings.Split(typeOf.Field(index).Tag.Get("json"), ",")[0]
		if name == "" || name == "-" {
			return ErrInvalidMessage
		}
		if _, exists := fields[name]; !exists {
			return ErrInvalidMessage
		}
	}
	return nil
}
