package bootstrapprotocol

import (
	"encoding/json"
	"errors"
	"testing"
)

var dispatcherTestIdentity = RuntimeIdentity{
	PluginID:       "org.example.sample",
	PluginVersion:  "1.0.0",
	InstanceID:     "instance-1",
	ArtifactSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
}

const dispatcherTestSession = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func dispatcherEnvelope(t *testing.T, messageType MessageType, operationID *string, body any) Envelope {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return Envelope{
		ProtocolVersion:      ProtocolVersion,
		Type:                 messageType,
		MessageID:            "message-1",
		Sequence:             3,
		SessionID:            dispatcherTestSession,
		RuntimeIdentity:      dispatcherTestIdentity,
		AttachmentGeneration: 1,
		OperationID:          operationID,
		Body:                 raw,
	}
}

func operationID(value string) *string { return &value }

func TestBootstrapDispatcherEnforcesDirectionAndDormantActivation(t *testing.T) {
	dispatcher, err := NewDispatcher(RoleBootstrap, dispatcherTestIdentity, 1, dispatcherTestSession)
	if err != nil {
		t.Fatal(err)
	}
	activation := dispatcherEnvelope(t, Activate, operationID("activate-1"), ActivateBody{
		ExpectedConfigurationDigest: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		ExpectedPayloadSHA256:       "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
	})
	event, err := dispatcher.Dispatch(activation)
	if err != nil {
		t.Fatalf("Dispatch(activate): %v", err)
	}
	if event.Activate == nil || dispatcher.State() != StateActivating {
		t.Fatalf("activation event/state = %#v/%q", event.Activate, dispatcher.State())
	}
	if _, err := dispatcher.Dispatch(activation); !errors.Is(err, ErrDispatcherState) {
		t.Fatalf("duplicate activation error = %v, want ErrDispatcherState", err)
	}

	hostOnly := dispatcherEnvelope(t, StatusResponse, nil, StatusResponseBody{
		State: StateDormant, PayloadObservation: PayloadAbsent,
	})
	if _, err := dispatcher.Dispatch(hostOnly); !errors.Is(err, ErrDispatcherDirection) {
		t.Fatalf("wrong-direction message error = %v, want ErrDispatcherDirection", err)
	}
}

func TestHostDispatcherCorrelatesOperationAcknowledgements(t *testing.T) {
	dispatcher, err := NewDispatcher(RoleHost, dispatcherTestIdentity, 1, dispatcherTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.BeginOperation("activate", "activate-1"); err != nil {
		t.Fatalf("BeginOperation(): %v", err)
	}

	wrong := dispatcherEnvelope(t, OperationAck, operationID("other-operation"), OperationAckBody{
		Operation: "activate", Result: "accepted", State: StateActivating,
		PayloadObservation: PayloadAbsent,
	})
	if _, err := dispatcher.Dispatch(wrong); !errors.Is(err, ErrDispatcherCorrelation) {
		t.Fatalf("wrong operation acknowledgement error = %v, want ErrDispatcherCorrelation", err)
	}

	accepted := dispatcherEnvelope(t, OperationAck, operationID("activate-1"), OperationAckBody{
		Operation: "activate", Result: "accepted", State: StateActivating,
		PayloadObservation: PayloadAbsent,
	})
	if _, err := dispatcher.Dispatch(accepted); err != nil {
		t.Fatalf("Dispatch(accepted): %v", err)
	}
	if dispatcher.State() != StateActivating {
		t.Fatalf("state after accepted = %q, want activating", dispatcher.State())
	}

	succeeded := dispatcherEnvelope(t, OperationAck, operationID("activate-1"), OperationAckBody{
		Operation: "activate", Result: "succeeded", State: StateActive,
		PayloadObservation: PayloadPresent,
	})
	if _, err := dispatcher.Dispatch(succeeded); err != nil {
		t.Fatalf("Dispatch(succeeded): %v", err)
	}
	if dispatcher.State() != StateActive {
		t.Fatalf("state after succeeded = %q, want active", dispatcher.State())
	}
	if err := dispatcher.BeginOperation("deactivate", "deactivate-1"); err != nil {
		t.Fatalf("BeginOperation(deactivate): %v", err)
	}
}

func TestDispatcherRejectsIdentityAndObservationMismatch(t *testing.T) {
	dispatcher, err := NewDispatcher(RoleHost, dispatcherTestIdentity, 1, dispatcherTestSession)
	if err != nil {
		t.Fatal(err)
	}
	message := dispatcherEnvelope(t, StatusResponse, nil, StatusResponseBody{
		State: StateDormant, PayloadObservation: PayloadPresent,
	})
	if _, err := dispatcher.Dispatch(message); !errors.Is(err, ErrDispatcherState) {
		t.Fatalf("contradictory observation error = %v, want ErrDispatcherState", err)
	}

	message = dispatcherEnvelope(t, StatusResponse, nil, StatusResponseBody{
		State: StateDormant, PayloadObservation: PayloadAbsent,
	})
	message.AttachmentGeneration++
	if _, err := dispatcher.Dispatch(message); !errors.Is(err, ErrDispatcherIdentity) {
		t.Fatalf("generation mismatch error = %v, want ErrDispatcherIdentity", err)
	}
}

func TestHostDispatcherSerializesStateChangingOperations(t *testing.T) {
	dispatcher, err := NewDispatcher(RoleHost, dispatcherTestIdentity, 1, dispatcherTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.BeginOperation("activate", "activate-1"); err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.BeginOperation("deactivate", "deactivate-1"); !errors.Is(err, ErrDispatcherState) {
		t.Fatalf("concurrent operation error = %v, want ErrDispatcherState", err)
	}
}

func TestBootstrapDispatcherCompletesOperationsBeforeNextTransition(t *testing.T) {
	dispatcher, err := NewDispatcher(RoleBootstrap, dispatcherTestIdentity, 1, dispatcherTestSession)
	if err != nil {
		t.Fatal(err)
	}
	activation := dispatcherEnvelope(t, Activate, operationID("activate-1"), ActivateBody{
		ExpectedConfigurationDigest: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		ExpectedPayloadSHA256:       "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
	})
	if _, err := dispatcher.Dispatch(activation); err != nil {
		t.Fatalf("Dispatch(activate): %v", err)
	}
	if err := dispatcher.CompleteOperation("activate-1", "succeeded", StateActive, PayloadPresent); err != nil {
		t.Fatalf("CompleteOperation(activate): %v", err)
	}
	deactivation := dispatcherEnvelope(t, Deactivate, operationID("deactivate-1"), DeactivateBody{Reason: "host_request"})
	if _, err := dispatcher.Dispatch(deactivation); err != nil {
		t.Fatalf("Dispatch(deactivate): %v", err)
	}
	if err := dispatcher.CompleteOperation("deactivate-1", "succeeded", StateDormant, PayloadAbsent); err != nil {
		t.Fatalf("CompleteOperation(deactivate): %v", err)
	}
	if dispatcher.State() != StateDormant {
		t.Fatalf("final state = %q, want dormant", dispatcher.State())
	}
}

func TestHostDispatcherRejectsUncommandedStateRegression(t *testing.T) {
	dispatcher, err := NewDispatcher(RoleHost, dispatcherTestIdentity, 1, dispatcherTestSession)
	if err != nil {
		t.Fatal(err)
	}
	message := dispatcherEnvelope(t, Heartbeat, nil, HeartbeatBody{
		State: StateActive, PayloadObservation: PayloadPresent,
	})
	if _, err := dispatcher.Dispatch(message); !errors.Is(err, ErrDispatcherState) {
		t.Fatalf("uncommanded active heartbeat error = %v, want ErrDispatcherState", err)
	}
}

func TestBootstrapDispatcherRequiresPayloadAbsentBeforeShutdown(t *testing.T) {
	dispatcher, err := NewDispatcher(RoleBootstrap, dispatcherTestIdentity, 1, dispatcherTestSession)
	if err != nil {
		t.Fatal(err)
	}
	shutdown := dispatcherEnvelope(t, Shutdown, operationID("shutdown-1"), ShutdownBody{})
	if _, err := dispatcher.Dispatch(shutdown); err != nil {
		t.Fatalf("Dispatch(shutdown): %v", err)
	}
	if err := dispatcher.CompleteShutdown("shutdown-1", "accepted"); err != nil {
		t.Fatalf("CompleteShutdown(): %v", err)
	}
	if dispatcher.State() != StateStopping {
		t.Fatalf("state after shutdown acknowledgement = %q, want stopping", dispatcher.State())
	}
	if _, err := dispatcher.Dispatch(shutdown); !errors.Is(err, ErrDispatcherState) {
		t.Fatalf("duplicate shutdown error = %v, want ErrDispatcherState", err)
	}
}


func TestDispatcherRejectsConnectionBindingMismatches(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Envelope)
	}{
		{
			name: "session",
			mutate: func(message *Envelope) {
				message.SessionID = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
			},
		},
		{
			name: "runtime identity",
			mutate: func(message *Envelope) {
				message.RuntimeIdentity.InstanceID = "another-instance"
			},
		},
		{
			name: "attachment generation",
			mutate: func(message *Envelope) {
				message.AttachmentGeneration++
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dispatcher, err := NewDispatcher(RoleHost, dispatcherTestIdentity, 1, dispatcherTestSession)
			if err != nil {
				t.Fatal(err)
			}
			message := dispatcherEnvelope(t, Heartbeat, nil, HeartbeatBody{
				State: StateDormant, PayloadObservation: PayloadAbsent,
			})
			test.mutate(&message)
			if _, err := dispatcher.Dispatch(message); !errors.Is(err, ErrDispatcherIdentity) {
				t.Fatalf("Dispatch() error = %v, want ErrDispatcherIdentity", err)
			}
			if dispatcher.State() != StateDormant {
				t.Fatalf("state after rejected message = %q, want dormant", dispatcher.State())
			}
		})
	}
}

func TestDispatcherFatalErrorMovesStateToUnknown(t *testing.T) {
	for _, role := range []PeerRole{RoleHost, RoleBootstrap} {
		t.Run(map[PeerRole]string{RoleHost: "host", RoleBootstrap: "bootstrap"}[role], func(t *testing.T) {
			dispatcher, err := NewDispatcher(role, dispatcherTestIdentity, 1, dispatcherTestSession)
			if err != nil {
				t.Fatal(err)
			}
			message := dispatcherEnvelope(t, Error, nil, ErrorBody{Code: "FATAL_PROTOCOL", Fatal: true})
			event, err := dispatcher.Dispatch(message)
			if err != nil {
				t.Fatalf("Dispatch(fatal error): %v", err)
			}
			if event.Error == nil || !event.Error.Fatal {
				t.Fatalf("fatal error event = %#v", event.Error)
			}
			if dispatcher.State() != StateUnknown {
				t.Fatalf("state after fatal error = %q, want unknown", dispatcher.State())
			}
		})
	}
}

func TestBootstrapDispatcherRequiresProofForSuccessfulCompletion(t *testing.T) {
	dispatcher, err := NewDispatcher(RoleBootstrap, dispatcherTestIdentity, 1, dispatcherTestSession)
	if err != nil {
		t.Fatal(err)
	}
	activation := dispatcherEnvelope(t, Activate, operationID("activate-proof"), ActivateBody{
		ExpectedConfigurationDigest: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		ExpectedPayloadSHA256:       "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
	})
	if _, err := dispatcher.Dispatch(activation); err != nil {
		t.Fatalf("Dispatch(activate): %v", err)
	}
	if err := dispatcher.CompleteOperation("activate-proof", "succeeded", StateActive, PayloadAbsent); !errors.Is(err, ErrDispatcherState) {
		t.Fatalf("completion without payload proof error = %v, want ErrDispatcherState", err)
	}
	if dispatcher.State() != StateActivating {
		t.Fatalf("state after rejected completion = %q, want activating", dispatcher.State())
	}
	if err := dispatcher.CompleteOperation("activate-proof", "succeeded", StateActive, PayloadPresent); err != nil {
		t.Fatalf("completion with payload proof: %v", err)
	}
}

func TestHostDispatcherShutdownAcknowledgementCorrelation(t *testing.T) {
	dispatcher, err := NewDispatcher(RoleHost, dispatcherTestIdentity, 1, dispatcherTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.BeginOperation("shutdown", "shutdown-1"); err != nil {
		t.Fatalf("BeginOperation(shutdown): %v", err)
	}

	wrong := dispatcherEnvelope(t, ShutdownAck, operationID("shutdown-other"), ShutdownAckBody{Result: "accepted"})
	if _, err := dispatcher.Dispatch(wrong); !errors.Is(err, ErrDispatcherCorrelation) {
		t.Fatalf("wrong shutdown acknowledgement error = %v, want ErrDispatcherCorrelation", err)
	}

	accepted := dispatcherEnvelope(t, ShutdownAck, operationID("shutdown-1"), ShutdownAckBody{Result: "accepted"})
	if _, err := dispatcher.Dispatch(accepted); err != nil {
		t.Fatalf("Dispatch(accepted shutdown): %v", err)
	}
	if dispatcher.State() != StateStopping {
		t.Fatalf("state after accepted shutdown = %q, want stopping", dispatcher.State())
	}
}
