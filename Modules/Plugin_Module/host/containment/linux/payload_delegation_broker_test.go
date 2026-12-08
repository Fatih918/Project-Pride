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

type payloadBrokerSystemdReaderStub struct {
	snapshot SystemdUnitSnapshot
	err      error
}

func (s payloadBrokerSystemdReaderStub) ReadUnit(context.Context, string) (SystemdUnitSnapshot, error) {
	return s.snapshot, s.err
}

type payloadBrokerIdentityStub struct {
	identity PayloadBrokerIdentity
	err      error
}

func (s payloadBrokerIdentityStub) ResolvePayloadBrokerIdentity(context.Context, CgroupBinding) (PayloadBrokerIdentity, error) {
	return s.identity, s.err
}

func readySystemdPayloadBrokerBinding() CgroupBinding {
	request := validProvisionRequest()
	request.DeploymentMode = DeploymentSystemdService
	request.ManagerUnit = "pride-host.service"
	request.Generation = 3
	runtimeName := runtimeCgroupName(request)
	return CgroupBinding{
		Identity: request.Identity, OperationID: request.OperationID, HostSessionID: request.HostSessionID,
		Generation: 3, Revision: 1, DeploymentMode: DeploymentSystemdService,
		ManagerUnit:  "pride-host.service",
		RelativePath: "system.slice/pride-host.service/" + runtimeName + "/bootstrap",
		State:        CgroupBindingReady, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
}

func TestSQLitePayloadBrokerBindingResolverRequiresExactReadySystemdGeneration(t *testing.T) {
	binding := readySystemdPayloadBrokerBinding()
	store := &provisionerTestStore{latest: binding, has: true}
	reader := payloadBrokerSystemdReaderStub{snapshot: SystemdUnitSnapshot{
		Name: binding.ManagerUnit, ControlGroup: "/system.slice/pride-host.service",
		ActiveState: "active", Delegate: true, DelegateControllers: append([]string(nil), requiredControllers...),
	}}
	identity := payloadBrokerIdentityStub{identity: PayloadBrokerIdentity{BootstrapUID: 1200, BootstrapGID: 1200, PayloadUID: 1201, PayloadGID: 1201}}
	resolver, err := NewSQLitePayloadBrokerBindingResolver(store, binding.HostSessionID, reader, identity)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := resolver.ResolvePayloadBrokerRuntime(context.Background(), PayloadBrokerRequest{
		Version: payloadBrokerProtocolVersion, Action: PayloadBrokerCreatePayload,
		InstanceID: binding.Identity.InstanceID, OperationID: binding.OperationID, Generation: binding.Generation,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.InstanceID != binding.Identity.InstanceID || resolved.OperationID != binding.OperationID ||
		resolved.Generation != binding.Generation || resolved.BootstrapPath != binding.RelativePath ||
		resolved.BootstrapUID != identity.identity.BootstrapUID || resolved.BootstrapGID != identity.identity.BootstrapGID ||
		resolved.PayloadUID != identity.identity.PayloadUID || resolved.PayloadGID != identity.identity.PayloadGID {
		t.Fatalf("resolved runtime does not match Host binding: %+v", resolved)
	}
}

func TestSQLitePayloadBrokerBindingResolverRejectsStaleOrRevokedBinding(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*CgroupBinding)
	}{
		{"stale generation", func(b *CgroupBinding) { b.Generation++ }},
		{"wrong operation", func(b *CgroupBinding) { b.OperationID = "other-operation" }},
		{"wrong Host session", func(b *CgroupBinding) { b.HostSessionID = "other-session" }},
		{"wrong runtime path", func(b *CgroupBinding) { b.RelativePath = "system.slice/pride-host.service/runtime-attacker/bootstrap" }},
		{"revoked", func(b *CgroupBinding) { b.State = CgroupBindingRevoked }},
		{"removed", func(b *CgroupBinding) { b.State = CgroupBindingRevoked; b.Removed = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binding := readySystemdPayloadBrokerBinding()
			tc.edit(&binding)
			store := &provisionerTestStore{latest: binding, has: true}
			reader := payloadBrokerSystemdReaderStub{snapshot: SystemdUnitSnapshot{
				Name: "pride-host.service", ControlGroup: "/system.slice/pride-host.service",
				ActiveState: "active", Delegate: true, DelegateControllers: append([]string(nil), requiredControllers...),
			}}
			resolver, err := NewSQLitePayloadBrokerBindingResolver(store, "host-session-1", reader,
				payloadBrokerIdentityStub{identity: PayloadBrokerIdentity{BootstrapUID: 1200, BootstrapGID: 1200, PayloadUID: 1201, PayloadGID: 1201}})
			if err != nil {
				t.Fatal(err)
			}
			_, err = resolver.ResolvePayloadBrokerRuntime(context.Background(), PayloadBrokerRequest{
				Version: payloadBrokerProtocolVersion, Action: PayloadBrokerCreatePayload,
				InstanceID: "runtime-1", OperationID: "operation-1", Generation: 3,
			})
			if !errors.Is(err, ErrPayloadBrokerBinding) {
				t.Fatalf("resolver error = %v, want binding rejection", err)
			}
		})
	}
}

func TestSQLitePayloadBrokerBindingResolverRejectsRootBootstrapIdentity(t *testing.T) {
	binding := readySystemdPayloadBrokerBinding()
	store := &provisionerTestStore{latest: binding, has: true}
	reader := payloadBrokerSystemdReaderStub{snapshot: SystemdUnitSnapshot{
		Name: binding.ManagerUnit, ControlGroup: "/system.slice/pride-host.service",
		ActiveState: "active", Delegate: true, DelegateControllers: append([]string(nil), requiredControllers...),
	}}
	resolver, err := NewSQLitePayloadBrokerBindingResolver(store, binding.HostSessionID, reader,
		payloadBrokerIdentityStub{identity: PayloadBrokerIdentity{BootstrapUID: 0, BootstrapGID: 1200, PayloadUID: 1201, PayloadGID: 1201}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = resolver.ResolvePayloadBrokerRuntime(context.Background(), PayloadBrokerRequest{
		Version: payloadBrokerProtocolVersion, Action: PayloadBrokerCreatePayload,
		InstanceID: binding.Identity.InstanceID, OperationID: binding.OperationID, Generation: binding.Generation,
	})
	if !errors.Is(err, ErrPayloadBrokerBinding) {
		t.Fatalf("resolver error = %v, want root identity rejection", err)
	}
}

func TestSQLitePayloadBrokerBindingResolverRejectsSharedBootstrapPayloadUID(t *testing.T) {
	binding := readySystemdPayloadBrokerBinding()
	store := &provisionerTestStore{latest: binding, has: true}
	reader := payloadBrokerSystemdReaderStub{snapshot: SystemdUnitSnapshot{
		Name: binding.ManagerUnit, ControlGroup: "/system.slice/pride-host.service",
		ActiveState: "active", Delegate: true, DelegateControllers: append([]string(nil), requiredControllers...),
	}}
	resolver, err := NewSQLitePayloadBrokerBindingResolver(store, binding.HostSessionID, reader,
		payloadBrokerIdentityStub{identity: PayloadBrokerIdentity{
			BootstrapUID: 1200, BootstrapGID: 1200, PayloadUID: 1200, PayloadGID: 1201,
		}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = resolver.ResolvePayloadBrokerRuntime(context.Background(), PayloadBrokerRequest{
		Version: payloadBrokerProtocolVersion, Action: PayloadBrokerCreatePayload,
		InstanceID: binding.Identity.InstanceID, OperationID: binding.OperationID, Generation: binding.Generation,
	})
	if !errors.Is(err, ErrPayloadBrokerBinding) {
		t.Fatalf("resolver error = %v, want shared-UID rejection", err)
	}
}

func TestSQLitePayloadBrokerBindingResolverRequiresLiveDelegatedUnit(t *testing.T) {
	binding := readySystemdPayloadBrokerBinding()
	store := &provisionerTestStore{latest: binding, has: true}
	cases := []struct {
		name     string
		snapshot SystemdUnitSnapshot
	}{
		{"inactive", SystemdUnitSnapshot{Name: binding.ManagerUnit, ControlGroup: "/system.slice/pride-host.service", ActiveState: "inactive", Delegate: true, DelegateControllers: requiredControllers}},
		{"not delegated", SystemdUnitSnapshot{Name: binding.ManagerUnit, ControlGroup: "/system.slice/pride-host.service", ActiveState: "active", Delegate: false, DelegateControllers: requiredControllers}},
		{"missing controller", SystemdUnitSnapshot{Name: binding.ManagerUnit, ControlGroup: "/system.slice/pride-host.service", ActiveState: "active", Delegate: true}},
		{"wrong unit", SystemdUnitSnapshot{Name: "other.service", ControlGroup: "/system.slice/pride-host.service", ActiveState: "active", Delegate: true, DelegateControllers: requiredControllers}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolver, err := NewSQLitePayloadBrokerBindingResolver(store, binding.HostSessionID,
				payloadBrokerSystemdReaderStub{snapshot: tc.snapshot}, payloadBrokerIdentityStub{identity: PayloadBrokerIdentity{BootstrapUID: 1, BootstrapGID: 1, PayloadUID: 2, PayloadGID: 2}})
			if err != nil {
				t.Fatal(err)
			}
			_, err = resolver.ResolvePayloadBrokerRuntime(context.Background(), PayloadBrokerRequest{
				Version: payloadBrokerProtocolVersion, Action: PayloadBrokerCreatePayload,
				InstanceID: binding.Identity.InstanceID, OperationID: binding.OperationID, Generation: binding.Generation,
			})
			if !errors.Is(err, ErrPayloadBrokerBinding) {
				t.Fatalf("resolver error = %v, want binding rejection", err)
			}
		})
	}
}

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

func exchangePayloadBrokerRequest(t *testing.T, broker *PayloadDelegationBroker, raw string) (payloadBrokerResponse, error) {
	t.Helper()
	socketPath := t.TempDir() + "/broker.sock"
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	serverResult := make(chan error, 1)
	go func() {
		conn, acceptErr := listener.AcceptUnix()
		if acceptErr != nil {
			serverResult <- acceptErr
			return
		}
		serverResult <- broker.ServeConn(context.Background(), conn)
	}()

	client, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Write([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	if err := client.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	var response payloadBrokerResponse
	if err := json.NewDecoder(client).Decode(&response); err != nil {
		t.Fatal(err)
	}
	return response, <-serverResult
}

func validPayloadBrokerRequest() PayloadBrokerRequest {
	return PayloadBrokerRequest{
		Version: payloadBrokerProtocolVersion, Action: PayloadBrokerCreatePayload,
		InstanceID: "runtime-1", OperationID: "operation-1", Generation: 3,
	}
}

func matchingPayloadBrokerRuntime() PayloadBrokerRuntime {
	return PayloadBrokerRuntime{
		InstanceID: "runtime-1", OperationID: "operation-1", Generation: 3,
		BootstrapUID: uint32(os.Getuid()), BootstrapGID: uint32(os.Getgid()),
		PayloadUID: uint32(os.Getuid()) + 1, PayloadGID: uint32(os.Getgid()) + 1,
	}
}

func TestPayloadBrokerAuthorizesPeerAndExecutesExactGeneration(t *testing.T) {
	resolver := &payloadBrokerResolverStub{runtime: matchingPayloadBrokerRuntime()}
	operations := &payloadBrokerOperationsStub{}
	broker, err := NewPayloadDelegationBroker(resolver, operations)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(validPayloadBrokerRequest())
	if err != nil {
		t.Fatal(err)
	}
	response, serveErr := exchangePayloadBrokerRequest(t, broker, string(encoded))
	if serveErr != nil {
		t.Fatalf("ServeConn() error = %v", serveErr)
	}
	if !response.OK || response.Error != "" {
		t.Fatalf("response = %+v, want success", response)
	}
	if resolver.calls != 1 || operations.created != 1 || operations.killed != 0 {
		t.Fatalf("resolver calls=%d operations=%+v", resolver.calls, operations)
	}
}

func TestPayloadBrokerRejectsStaleGenerationBeforeOperation(t *testing.T) {
	runtime := matchingPayloadBrokerRuntime()
	runtime.Generation--
	resolver := &payloadBrokerResolverStub{runtime: runtime}
	operations := &payloadBrokerOperationsStub{}
	broker, err := NewPayloadDelegationBroker(resolver, operations)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(validPayloadBrokerRequest())
	response, serveErr := exchangePayloadBrokerRequest(t, broker, string(encoded))
	if !errors.Is(serveErr, ErrPayloadBrokerBinding) || response.OK {
		t.Fatalf("response=%+v ServeConn()=%v, want binding rejection", response, serveErr)
	}
	if operations.created != 0 || operations.killed != 0 {
		t.Fatalf("stale generation reached operations: %+v", operations)
	}
}

func TestPayloadBrokerRejectsMismatchedPeerUIDGID(t *testing.T) {
	runtime := matchingPayloadBrokerRuntime()
	runtime.BootstrapUID++
	resolver := &payloadBrokerResolverStub{runtime: runtime}
	operations := &payloadBrokerOperationsStub{}
	broker, err := NewPayloadDelegationBroker(resolver, operations)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(validPayloadBrokerRequest())
	response, serveErr := exchangePayloadBrokerRequest(t, broker, string(encoded))
	if !errors.Is(serveErr, ErrPayloadBrokerPeer) || response.OK {
		t.Fatalf("response=%+v ServeConn()=%v, want peer rejection", response, serveErr)
	}
	if operations.created != 0 || operations.killed != 0 {
		t.Fatalf("unauthorized peer reached operations: %+v", operations)
	}
}

func TestPayloadBrokerAuthenticatesBootstrapPrimaryGIDFromSOPEERCRED(t *testing.T) {
	runtime := matchingPayloadBrokerRuntime()
	runtime.BootstrapGID++
	resolver := &payloadBrokerResolverStub{runtime: runtime}
	operations := &payloadBrokerOperationsStub{}
	broker, err := NewPayloadDelegationBroker(resolver, operations)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(validPayloadBrokerRequest())
	response, serveErr := exchangePayloadBrokerRequest(t, broker, string(encoded))
	if !errors.Is(serveErr, ErrPayloadBrokerPeer) || response.OK {
		t.Fatalf("response=%+v ServeConn()=%v, want primary-GID peer rejection", response, serveErr)
	}
	if operations.created != 0 || operations.killed != 0 {
		t.Fatalf("wrong primary GID reached privileged operations: %+v", operations)
	}
}

func TestPayloadBrokerExecutesOnlyRequestedFixedOperation(t *testing.T) {
	request := validPayloadBrokerRequest()
	request.Action = PayloadBrokerKillPayload
	resolver := &payloadBrokerResolverStub{runtime: matchingPayloadBrokerRuntime()}
	operations := &payloadBrokerOperationsStub{}
	broker, err := NewPayloadDelegationBroker(resolver, operations)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(request)
	response, serveErr := exchangePayloadBrokerRequest(t, broker, string(encoded))
	if serveErr != nil || !response.OK {
		t.Fatalf("response=%+v ServeConn()=%v, want successful kill request", response, serveErr)
	}
	if operations.created != 0 || operations.killed != 1 {
		t.Fatalf("operation dispatch mismatch: %+v", operations)
	}
}

func TestPayloadBrokerRejectsCallerControlledPathsBeforeResolution(t *testing.T) {
	resolver := &payloadBrokerResolverStub{runtime: matchingPayloadBrokerRuntime()}
	operations := &payloadBrokerOperationsStub{}
	broker, err := NewPayloadDelegationBroker(resolver, operations)
	if err != nil {
		t.Fatal(err)
	}
	raw := `{"version":1,"action":"create-payload","instance_id":"runtime-1","operation_id":"operation-1","generation":3,"cgroup_path":"/sys/fs/cgroup/attacker"}`
	response, serveErr := exchangePayloadBrokerRequest(t, broker, raw)
	if !errors.Is(serveErr, ErrPayloadBrokerRequest) || response.OK {
		t.Fatalf("response=%+v ServeConn()=%v, want invalid request", response, serveErr)
	}
	if resolver.calls != 0 || operations.created != 0 {
		t.Fatalf("untrusted path request reached resolver/operations: resolver=%d operations=%+v", resolver.calls, operations)
	}
}

func TestPayloadBrokerRejectsTrailingJSONAndOversizedRequest(t *testing.T) {
	resolver := &payloadBrokerResolverStub{runtime: matchingPayloadBrokerRuntime()}
	operations := &payloadBrokerOperationsStub{}
	broker, err := NewPayloadDelegationBroker(resolver, operations)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(validPayloadBrokerRequest())
	for _, raw := range []string{string(encoded) + `{}`, string(encoded) + string(make([]byte, 5000))} {
		response, serveErr := exchangePayloadBrokerRequest(t, broker, raw)
		if !errors.Is(serveErr, ErrPayloadBrokerRequest) || response.OK {
			t.Fatalf("response=%+v ServeConn()=%v, want protocol rejection", response, serveErr)
		}
	}
	if resolver.calls != 0 || operations.created != 0 {
		t.Fatalf("malformed request reached resolver/operations: resolver=%d operations=%+v", resolver.calls, operations)
	}
}

func TestPayloadBrokerRejectsInvalidGenerationAndAction(t *testing.T) {
	valid := validPayloadBrokerRequest()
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

func TestPayloadBrokerRejectsNilDependencies(t *testing.T) {
	if _, err := NewPayloadDelegationBroker(nil, &payloadBrokerOperationsStub{}); !errors.Is(err, ErrPayloadBrokerRequest) {
		t.Fatalf("nil resolver error = %v", err)
	}
	if _, err := NewPayloadDelegationBroker(&payloadBrokerResolverStub{}, nil); !errors.Is(err, ErrPayloadBrokerRequest) {
		t.Fatalf("nil operations error = %v", err)
	}
}
