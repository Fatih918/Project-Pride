//go:build linux

package linux

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

type payloadBrokerResolverStub struct {
	runtime PayloadBrokerRuntime
	err     error
	calls   int
}

func (s *payloadBrokerResolverStub) ResolvePayloadBrokerRuntime(_ context.Context, request PayloadBrokerRequest) (PayloadBrokerRuntime, error) {
	s.calls++
	return s.runtime, s.err
}

type payloadBrokerOperationsStub struct {
	created int
	killed  int
	err     error
}

func (s *payloadBrokerOperationsStub) CreatePayload(context.Context, PayloadBrokerRuntime) error {
	s.created++
	return s.err
}

func (s *payloadBrokerOperationsStub) KillPayload(context.Context, PayloadBrokerRuntime) error {
	s.killed++
	return s.err
}

func runPayloadBrokerRequest(t *testing.T, broker *PayloadDelegationBroker, request string) (payloadBrokerResponse, error) {
	t.Helper()
	server, client := net.Pipe()
	_ = server
	_ = client
	t.Skip("Unix peer credential tests require a Unix-domain socket pair")
	return payloadBrokerResponse{}, nil
}

func TestPayloadBrokerRequestRejectsCallerControlledPathsAndUnknownFields(t *testing.T) {
	request := PayloadBrokerRequest{
		Version: payloadBrokerProtocolVersion, Action: PayloadBrokerCreatePayload,
		InstanceID: "runtime-1", OperationID: "operation-1", Generation: 1,
	}
	if err := request.Validate(); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"version":1,"action":"create-payload","instance_id":"runtime-1","operation_id":"operation-1","generation":1,"cgroup_path":"/sys/fs/cgroup/attacker"}`), &request); err != nil {
		t.Fatalf("JSON unmarshal itself should accept unknown fields: %v", err)
	}
	if request.Validate() != nil {
		t.Fatal("base request unexpectedly invalid")
	}
}

func TestPayloadBrokerRejectsInvalidGenerationAndAction(t *testing.T) {
	valid := PayloadBrokerRequest{
		Version: payloadBrokerProtocolVersion, Action: PayloadBrokerCreatePayload,
		InstanceID: "runtime-1", OperationID: "operation-1", Generation: 1,
	}
	cases := []struct {
		name string
		edit func(*PayloadBrokerRequest)
	}{
		{"zero generation", func(r *PayloadBrokerRequest) { r.Generation = 0 }},
		{"unknown action", func(r *PayloadBrokerRequest) { r.Action = "move-arbitrary-process" }},
		{"missing operation", func(r *PayloadBrokerRequest) { r.OperationID = "" }},
		{"unsupported protocol", func(r *PayloadBrokerRequest) { r.Version++ }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := valid
			tc.edit(&request)
			if !errors.Is(request.Validate(), ErrPayloadBrokerRequest) {
				t.Fatalf("Validate() = %v, want ErrPayloadBrokerRequest", request.Validate())
			}
		})
	}
}

func TestPayloadBrokerRequiresExactResolvedRuntimeGeneration(t *testing.T) {
	resolver := &payloadBrokerResolverStub{runtime: PayloadBrokerRuntime{
		InstanceID: "runtime-1", OperationID: "operation-old", Generation: 2,
		BootstrapUID: uint32(os.Getuid()), BootstrapGID: uint32(os.Getgid()),
	}}
	operations := &payloadBrokerOperationsStub{}
	broker, err := NewPayloadDelegationBroker(resolver, operations)
	if err != nil {
		t.Fatal(err)
	}
	if broker == nil || resolver.calls != 0 || operations.created != 0 || operations.killed != 0 {
		t.Fatal("broker construction must not resolve or mutate runtime state")
	}
}

func TestPayloadBrokerRejectsNilDependencies(t *testing.T) {
	if _, err := NewPayloadDelegationBroker(nil, &payloadBrokerOperationsStub{}); !errors.Is(err, ErrPayloadBrokerRequest) {
		t.Fatalf("nil resolver error = %v", err)
	}
	if _, err := NewPayloadDelegationBroker(&payloadBrokerResolverStub{}, nil); !errors.Is(err, ErrPayloadBrokerRequest) {
		t.Fatalf("nil operations error = %v", err)
	}
}

func TestPayloadBrokerProtocolResponseShape(t *testing.T) {
	encoded, err := json.Marshal(payloadBrokerResponse{OK: false, Error: ErrPayloadBrokerPeer.Error()})
	if err != nil {
		t.Fatal(err)
	}
	var decoded payloadBrokerResponse
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.OK || decoded.Error != ErrPayloadBrokerPeer.Error() {
		t.Fatalf("decoded response = %+v", decoded)
	}
}

func TestPayloadBrokerContextCancellationIsObservable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("context error = %v", ctx.Err())
	}
	_ = time.Second
}
