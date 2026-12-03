package bootstrapendpoint

import (
	"context"
	"errors"
	"net"
	"strconv"
	"sync"
	"testing"

	"pride-plugin-module/host/runtimeattachment"
)

type fakeEndpoint struct {
	descriptor Descriptor
	closed     bool
	mu         sync.Mutex
}

func (e *fakeEndpoint) Descriptor() Descriptor { return e.descriptor }

func (e *fakeEndpoint) AcceptPeer(context.Context) (PeerConnection, error) {
	return PeerConnection{}, errors.New("not implemented")
}

func (e *fakeEndpoint) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	return nil
}

func (e *fakeEndpoint) isClosed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closed
}

type fakeFactory struct {
	endpoint Endpoint
	err      error
	calls    int
}

func (f *fakeFactory) Create(context.Context, Request) (Endpoint, error) {
	f.calls++
	return f.endpoint, f.err
}

func testRequest(generation int64) Request {
	return Request{
		Identity: runtimeattachment.RuntimeIdentity{
			InstanceID:     "instance-1",
			PluginID:       "example.plugin",
			PluginVersion:  "1.0.0",
			ArtifactSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
		AttachmentGeneration: generation,
		Platform:             PlatformLinux,
	}
}

func testEndpoint() *fakeEndpoint {
	return &fakeEndpoint{descriptor: Descriptor{
		WorkspaceLocator: "/private/pride/runtime/instance-1",
		EndpointLocator:  "/private/pride/runtime/instance-1/bootstrap.sock",
	}}
}

func TestManagerCreatesAndReturnsExactEndpoint(t *testing.T) {
	endpoint := testEndpoint()
	factory := &fakeFactory{endpoint: endpoint}
	manager, err := NewManager(factory)
	if err != nil {
		t.Fatal(err)
	}

	descriptor, err := manager.Create(context.Background(), testRequest(7))
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if descriptor != endpoint.descriptor {
		t.Fatalf("Create() descriptor = %#v, want %#v", descriptor, endpoint.descriptor)
	}
	got, gotDescriptor, ok := manager.Get(testRequest(7).Identity, 7)
	if !ok || got != endpoint || gotDescriptor != descriptor {
		t.Fatal("Get() did not return the exact owned endpoint")
	}
	if manager.Len() != 1 || factory.calls != 1 {
		t.Fatalf("Len() = %d, factory calls = %d", manager.Len(), factory.calls)
	}
}

func TestManagerRejectsOlderAndDuplicateGenerations(t *testing.T) {
	endpoint := testEndpoint()
	factory := &fakeFactory{endpoint: endpoint}
	manager, _ := NewManager(factory)
	if _, err := manager.Create(context.Background(), testRequest(8)); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Create(context.Background(), testRequest(7)); !errors.Is(err, ErrStaleGeneration) {
		t.Fatalf("older generation error = %v", err)
	}
	if _, err := manager.Create(context.Background(), testRequest(8)); !errors.Is(err, ErrEndpointExists) {
		t.Fatalf("duplicate generation error = %v", err)
	}
	if _, err := manager.Create(context.Background(), testRequest(9)); !errors.Is(err, ErrEndpointExists) {
		t.Fatalf("newer generation replacement error = %v", err)
	}
	if endpoint.isClosed() || factory.calls != 1 {
		t.Fatal("rejected create changed current endpoint ownership")
	}
}

func TestManagerRemoveIsGenerationSafeAndClosesEndpoint(t *testing.T) {
	endpoint := testEndpoint()
	manager, _ := NewManager(&fakeFactory{endpoint: endpoint})
	if _, err := manager.Create(context.Background(), testRequest(4)); err != nil {
		t.Fatal(err)
	}
	if manager.Remove(testRequest(3).Identity, 3) {
		t.Fatal("Remove() accepted stale generation")
	}
	if endpoint.isClosed() {
		t.Fatal("stale Remove() closed current endpoint")
	}
	if !manager.Remove(testRequest(4).Identity, 4) {
		t.Fatal("Remove() rejected current generation")
	}
	if !endpoint.isClosed() || manager.Len() != 0 {
		t.Fatal("Remove() did not close and release endpoint")
	}
}

func TestManagerClosesInvalidEndpointDescriptor(t *testing.T) {
	endpoint := &fakeEndpoint{}
	manager, _ := NewManager(&fakeFactory{endpoint: endpoint})
	if _, err := manager.Create(context.Background(), testRequest(1)); !errors.Is(err, ErrEndpointUnavailable) {
		t.Fatalf("Create() error = %v", err)
	}
	if !endpoint.isClosed() || manager.Len() != 0 {
		t.Fatal("invalid endpoint was not closed")
	}
}

func TestManagerCloseAllIsPermanentAndIdempotent(t *testing.T) {
	endpoint := testEndpoint()
	factory := &fakeFactory{endpoint: endpoint}
	manager, _ := NewManager(factory)
	if _, err := manager.Create(context.Background(), testRequest(1)); err != nil {
		t.Fatal(err)
	}
	manager.CloseAll()
	manager.CloseAll()
	if !endpoint.isClosed() || manager.Len() != 0 {
		t.Fatal("CloseAll() did not release endpoint")
	}
	if _, err := manager.Create(context.Background(), testRequest(2)); !errors.Is(err, ErrManagerClosed) {
		t.Fatalf("Create() after CloseAll() error = %v", err)
	}
	if factory.calls != 1 {
		t.Fatalf("factory calls = %d, want 1", factory.calls)
	}
}

func TestManagerRejectsCanceledContextBeforeFactory(t *testing.T) {
	factory := &fakeFactory{endpoint: testEndpoint()}
	manager, _ := NewManager(factory)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := manager.Create(ctx, testRequest(1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Create() error = %v", err)
	}
	if factory.calls != 0 {
		t.Fatal("factory called with canceled context")
	}
}

func TestPeerConnectionCarriesNetConnAndKernelIdentity(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	peer := PeerConnection{Conn: client, Peer: PeerIdentity{PID: 42, UID: 1000, GID: 1000}}
	if peer.Conn == nil || peer.Peer.PID != 42 || peer.Peer.UID != 1000 || peer.Peer.GID != 1000 {
		t.Fatal("peer connection did not preserve transport and peer identity")
	}
}

type blockingFactory struct {
	started  chan struct{}
	release  chan struct{}
	endpoint Endpoint
}

func (f *blockingFactory) Create(ctx context.Context, _ Request) (Endpoint, error) {
	close(f.started)
	select {
	case <-f.release:
		return f.endpoint, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestManagerFactoryRunsOutsideOwnershipLock(t *testing.T) {
	endpoint := testEndpoint()
	factory := &blockingFactory{
		started:  make(chan struct{}),
		release:  make(chan struct{}),
		endpoint: endpoint,
	}
	manager, _ := NewManager(factory)
	result := make(chan error, 1)
	go func() {
		_, err := manager.Create(context.Background(), testRequest(1))
		result <- err
	}()
	<-factory.started

	// A duplicate must be rejected from the in-flight reservation without
	// waiting for the platform factory to finish.
	if _, err := manager.Create(context.Background(), testRequest(1)); !errors.Is(err, ErrEndpointExists) {
		t.Fatalf("concurrent duplicate Create() error = %v", err)
	}

	// Shutdown must not wait for an untrusted or blocked platform factory.
	manager.CloseAll()
	close(factory.release)
	if err := <-result; !errors.Is(err, ErrManagerClosed) {
		t.Fatalf("in-flight Create() after shutdown error = %v", err)
	}
	if !endpoint.isClosed() {
		t.Fatal("endpoint returned after shutdown was not closed")
	}
	if manager.Len() != 0 {
		t.Fatalf("Len() after shutdown = %d, want 0", manager.Len())
	}
}

func TestManagerInFlightCreationReservesCapacity(t *testing.T) {
	factory := &blockingFactory{
		started:  make(chan struct{}),
		release:  make(chan struct{}),
		endpoint: testEndpoint(),
	}
	manager, _ := NewManager(factory)
	result := make(chan error, 1)
	go func() {
		_, err := manager.Create(context.Background(), testRequest(1))
		result <- err
	}()
	<-factory.started

	manager.mu.Lock()
	for i := 0; i < MaxEndpoints-1; i++ {
		identity := runtimeattachment.RuntimeIdentity{
			InstanceID:     "reserved-" + strconv.Itoa(i),
			PluginID:       "reserved.plugin-" + strconv.Itoa(i),
			PluginVersion:  "1.0.0",
			ArtifactSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		}
		manager.creating[identity] = endpointCreation{generation: 1}
	}
	manager.mu.Unlock()
	if _, err := manager.Create(context.Background(), Request{
		Identity: runtimeattachment.RuntimeIdentity{
			InstanceID:     "instance-3", PluginID:       "example.plugin-3",
			PluginVersion:  "1.0.0",
			ArtifactSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		},
		AttachmentGeneration: 1,
		Platform:             PlatformLinux,
	}); !errors.Is(err, ErrEndpointLimit) {
		t.Fatalf("Create() at reserved capacity error = %v", err)
	}
	manager.CloseAll()
	close(factory.release)
	<-result
}
