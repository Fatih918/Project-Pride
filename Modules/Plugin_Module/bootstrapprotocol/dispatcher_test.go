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
