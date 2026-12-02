package bootstrapprotocol

import (
	"errors"
	"sync"
)

var (
	ErrDispatcherState       = errors.New("bootstrap dispatcher state violation")
	ErrDispatcherDirection   = errors.New("bootstrap dispatcher message direction violation")
	ErrDispatcherCorrelation = errors.New("bootstrap dispatcher operation correlation failure")
	ErrDispatcherIdentity    = errors.New("bootstrap dispatcher connection identity mismatch")
)

type PeerRole uint8

const (
	RoleHost PeerRole = iota + 1
	RoleBootstrap
)

type DispatchEvent struct {
	Message        Envelope
	StatusRequest  *StatusRequestBody
	StatusResponse *StatusResponseBody
	Activate       *ActivateBody
	Deactivate     *DeactivateBody
	OperationAck   *OperationAckBody
	Heartbeat      *HeartbeatBody
	Shutdown       *ShutdownBody
	ShutdownAck    *ShutdownAckBody
	Error          *ErrorBody
}

type pendingOperation struct {
	id   string
	kind string
}

// Dispatcher applies role, connection-binding, operation-correlation, and
// state-compatibility rules after SessionConn has validated framing and sequence.
type Dispatcher struct {
	mu sync.Mutex

	role       PeerRole
	identity   RuntimeIdentity
	generation uint64
	sessionID  string
	state      State
	pending    *pendingOperation
}

func NewDispatcher(role PeerRole, identity RuntimeIdentity, generation uint64, sessionID string) (*Dispatcher, error) {
	if (role != RoleHost && role != RoleBootstrap) || identity.Validate() != nil ||
		generation == 0 || !hex256Pattern.MatchString(sessionID) {
		return nil, ErrDispatcherIdentity
	}
	return &Dispatcher{
		role:       role,
		identity:   identity,
		generation: generation,
		sessionID:  sessionID,
		state:      StateDormant,
	}, nil
}

// BeginOperation records a Host-originated state change before it is sent.
// It serializes activate, deactivate, and shutdown for this attachment.
func (d *Dispatcher) BeginOperation(operation, operationID string) error {
	if d == nil {
		return ErrDispatcherState
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.role != RoleHost || d.pending != nil || !identifierPattern.MatchString(operationID) {
		return ErrDispatcherState
	}
	switch operation {
	case "activate":
		if d.state != StateDormant {
			return ErrDispatcherState
		}
		d.state = StateActivating
	case "deactivate":
		if d.state != StateActive {
			return ErrDispatcherState
		}
		d.state = StateDeactivating
	case "shutdown":
		if d.state != StateDormant {
			return ErrDispatcherState
		}
		d.state = StateStopping
	default:
		return ErrDispatcherState
	}
	d.pending = &pendingOperation{id: operationID, kind: operation}
	return nil
}

// Dispatch accepts one already-decoded inbound message and returns a typed
// event. It does not perform process, authorization, persistence, or containment
// work; those remain responsibilities of Host/Core and the Bootstrap runtime.
func (d *Dispatcher) Dispatch(message Envelope) (DispatchEvent, error) {
	if d == nil {
		return DispatchEvent{}, ErrDispatcherState
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	if err := message.Validate(); err != nil {
		return DispatchEvent{}, err
	}
	if message.RuntimeIdentity != d.identity || message.AttachmentGeneration != d.generation ||
		message.SessionID != d.sessionID {
		return DispatchEvent{}, ErrDispatcherIdentity
	}

	event := DispatchEvent{Message: message}
	if d.role == RoleHost {
		return d.dispatchHost(message, event)
	}
	return d.dispatchBootstrap(message, event)
}

func (d *Dispatcher) dispatchHost(message Envelope, event DispatchEvent) (DispatchEvent, error) {
	switch message.Type {
	case StatusResponse:
		var body StatusResponseBody
		if err := decodeBody(message.Body, &body); err != nil || !observationCompatible(body.State, body.PayloadObservation) {
			return DispatchEvent{}, ErrDispatcherState
		}
		if !remoteStateTransitionAllowed(d.state, body.State, d.pending) {
			return DispatchEvent{}, ErrDispatcherState
		}
		d.state = body.State
		event.StatusResponse = &body
	case OperationAck:
		var body OperationAckBody
		if err := decodeBody(message.Body, &body); err != nil {
			return DispatchEvent{}, err
		}
		if d.pending == nil || message.OperationID == nil || *message.OperationID != d.pending.id ||
			body.Operation != d.pending.kind || !observationCompatible(body.State, body.PayloadObservation) {
			return DispatchEvent{}, ErrDispatcherCorrelation
		}
		if body.Result == "accepted" {
			if (body.Operation == "activate" && body.State != StateActivating) ||
				(body.Operation == "deactivate" && body.State != StateDeactivating) {
				return DispatchEvent{}, ErrDispatcherState
			}
		} else {
			switch body.Result {
			case "succeeded":
				if (body.Operation == "activate" && body.State != StateActive) ||
					(body.Operation == "deactivate" && body.State != StateDormant) {
					return DispatchEvent{}, ErrDispatcherState
				}
				d.pending = nil
			case "failed":
				if body.PayloadObservation == PayloadAbsent {
					d.state = StateDormant
				} else {
					d.state = StateUnknown
				}
				d.pending = nil
			case "unknown":
				if body.State != StateUnknown {
					return DispatchEvent{}, ErrDispatcherState
				}
				d.state = StateUnknown
				d.pending = nil
			}
		}
		if body.Result == "accepted" {
			d.state = body.State
		} else if body.Result == "succeeded" {
			d.state = body.State
		}
		event.OperationAck = &body
	case Heartbeat:
		var body HeartbeatBody
		if err := decodeBody(message.Body, &body); err != nil || !observationCompatible(body.State, body.PayloadObservation) {
			return DispatchEvent{}, ErrDispatcherState
		}
		if !remoteStateTransitionAllowed(d.state, body.State, d.pending) {
			return DispatchEvent{}, ErrDispatcherState
		}
		d.state = body.State
		event.Heartbeat = &body
	case ShutdownAck:
		var body ShutdownAckBody
		if err := decodeBody(message.Body, &body); err != nil || d.pending == nil ||
			d.pending.kind != "shutdown" || message.OperationID == nil || *message.OperationID != d.pending.id {
			return DispatchEvent{}, ErrDispatcherCorrelation
		}
		if body.Result == "rejected" {
			d.pending = nil
			d.state = StateDormant
		}
		event.ShutdownAck = &body
	case Error:
		var body ErrorBody
		if err := decodeBody(message.Body, &body); err != nil {
			return DispatchEvent{}, err
		}
		if body.Fatal {
			d.state = StateUnknown
		}
		event.Error = &body
	default:
		return DispatchEvent{}, ErrDispatcherDirection
	}
	return event, nil
}

func (d *Dispatcher) dispatchBootstrap(message Envelope, event DispatchEvent) (DispatchEvent, error) {
	switch message.Type {
	case StatusRequest:
		if d.state == StateStopped {
			return DispatchEvent{}, ErrDispatcherState
		}
		event.StatusRequest = &StatusRequestBody{}
	case Activate:
		if d.state != StateDormant || d.pending != nil {
			return DispatchEvent{}, ErrDispatcherState
		}
		var body ActivateBody
		if err := decodeBody(message.Body, &body); err != nil {
			return DispatchEvent{}, err
		}
		d.state = StateActivating
		d.pending = &pendingOperation{id: *message.OperationID, kind: "activate"}
		event.Activate = &body
	case Deactivate:
		if d.state != StateActive || d.pending != nil {
			return DispatchEvent{}, ErrDispatcherState
		}
		var body DeactivateBody
		if err := decodeBody(message.Body, &body); err != nil {
			return DispatchEvent{}, err
		}
		d.state = StateDeactivating
		d.pending = &pendingOperation{id: *message.OperationID, kind: "deactivate"}
		event.Deactivate = &body
	case Shutdown:
		if d.state != StateDormant || d.pending != nil {
			return DispatchEvent{}, ErrDispatcherState
		}
		event.Shutdown = &ShutdownBody{}
		d.state = StateStopping
		d.pending = &pendingOperation{id: *message.OperationID, kind: "shutdown"}
	case Error:
		var body ErrorBody
		if err := decodeBody(message.Body, &body); err != nil {
			return DispatchEvent{}, err
		}
		if body.Fatal {
			d.state = StateUnknown
		}
		event.Error = &body
	default:
		return DispatchEvent{}, ErrDispatcherDirection
	}
	return event, nil
}

// CompleteOperation records the Bootstrap-side outcome after its payload
// supervisor has completed the requested operation. A successful result is
// accepted only with the state and payload observation required by the contract.
func (d *Dispatcher) CompleteOperation(operationID, result string, state State, observation PayloadObservation) error {
	if d == nil {
		return ErrDispatcherState
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.role != RoleBootstrap || d.pending == nil || d.pending.id != operationID ||
		(d.pending.kind != "activate" && d.pending.kind != "deactivate") {
		return ErrDispatcherCorrelation
	}
	if !observationCompatible(state, observation) {
		return ErrDispatcherState
	}
	switch result {
	case "accepted":
		if (d.pending.kind == "activate" && state != StateActivating) ||
			(d.pending.kind == "deactivate" && state != StateDeactivating) {
			return ErrDispatcherState
		}
	case "succeeded":
		if (d.pending.kind == "activate" && (state != StateActive || observation != PayloadPresent)) ||
			(d.pending.kind == "deactivate" && (state != StateDormant || observation != PayloadAbsent)) {
			return ErrDispatcherState
		}
		d.pending = nil
	case "failed":
		if observation == PayloadAbsent && state != StateDormant {
			return ErrDispatcherState
		}
		if observation != PayloadAbsent && state != StateUnknown {
			return ErrDispatcherState
		}
		d.pending = nil
	case "unknown":
		if state != StateUnknown || observation != PayloadUnknown {
			return ErrDispatcherState
		}
		d.pending = nil
	default:
		return ErrDispatcherState
	}
	d.state = state
	return nil
}

// CompleteShutdown records the Bootstrap's bounded shutdown acknowledgement.
// The Host must still verify and reap the exact Bootstrap process independently.
func (d *Dispatcher) CompleteShutdown(operationID, result string) error {
	if d == nil {
		return ErrDispatcherState
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.role != RoleBootstrap || d.pending == nil || d.pending.kind != "shutdown" ||
		d.pending.id != operationID {
		return ErrDispatcherCorrelation
	}
	switch result {
	case "accepted":
		d.state = StateStopping
	case "rejected":
		d.state = StateDormant
	default:
		return ErrDispatcherState
	}
	d.pending = nil
	return nil
}

func (d *Dispatcher) State() State {
	if d == nil {
		return StateUnknown
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state
}

func observationCompatible(state State, observation PayloadObservation) bool {
	switch state {
	case StateDormant, StateStopped:
		return observation == PayloadAbsent
	case StateActive:
		return observation == PayloadPresent
	case StateUnknown:
		return observation == PayloadUnknown
	case StateActivating, StateDeactivating, StateStopping:
		return observation == PayloadAbsent || observation == PayloadPresent || observation == PayloadUnknown
	default:
		return false
	}
}

func remoteStateTransitionAllowed(current, next State, pending *pendingOperation) bool {
	if current == next || next == StateUnknown {
		return true
	}
	if pending != nil {
		switch pending.kind {
		case "activate":
			return current == StateActivating &&
				(next == StateActive || next == StateDormant || next == StateActivating)
		case "deactivate":
			return current == StateDeactivating && (next == StateDormant || next == StateDeactivating)
		case "shutdown":
			return current == StateStopping && (next == StateStopped || next == StateStopping)
		}
	}
	switch current {
	case StateDormant:
		return next == StateDormant
	case StateActive:
		return next == StateDeactivating
	case StateDeactivating:
		return next == StateDormant
	case StateStopping:
		return next == StateStopped
	case StateStopped, StateUnknown:
		return false
	default:
		return false
	}
}
