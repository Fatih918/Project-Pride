package credentialtransport

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"pride-host/identity"
	"pride-host/ipc"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

func testEvidence() (identity.Registration, ipc.PeerEvidence) {
	reg := identity.Registration{
		ID: "11111111111111111111111111111111", InstallationID: "installation-1", WorkloadID: "ai-module",
		PID: 123, UID: 1001, GID: 1001, BootID: "boot-test", ProcessGeneration: "boot-test:987",
		ExecutableIdentity: "2049:12345:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ExecutableSHA256:   "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		CgroupPath:         "/system.slice/pride-host.service/ai-module",
	}
	evidence := ipc.PeerEvidence{
		PID: reg.PID, UID: reg.UID, GID: reg.GID, BootID: reg.BootID,
		ProcessGeneration: reg.ProcessGeneration, ExecutableIdentity: reg.ExecutableIdentity,
		ExecutableSHA256: reg.ExecutableSHA256, CgroupPath: reg.CgroupPath,
	}
	return reg, evidence
}

func authenticatedContext(evidence ipc.PeerEvidence) context.Context {
	return peer.NewContext(context.Background(), &peer.Peer{AuthInfo: unixPeerAuthInfo{evidence: evidence}})
}

func TestUnaryInterceptorResolvesPrincipalFromRegistry(t *testing.T) {
	reg, evidence := testEvidence()
	registry := identity.NewRegistry()
	if err := registry.Register(reg); err != nil {
		t.Fatal(err)
	}
	_, err := UnaryServerInterceptor(registry)(authenticatedContext(evidence), "request", &grpc.UnaryServerInfo{}, func(ctx context.Context, _ any) (any, error) {
		principal, ok := PrincipalFromContext(ctx)
		if !ok {
			t.Fatal("principal missing from handler context")
		}
		if principal.RegistrationID != reg.ID || principal.InstallationID != reg.InstallationID || principal.WorkloadID != reg.WorkloadID {
			t.Fatalf("unexpected principal: %+v", principal)
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestUnaryInterceptorRechecksRevocationOnEveryRPC(t *testing.T) {
	reg, evidence := testEvidence()
	registry := identity.NewRegistry()
	if err := registry.Register(reg); err != nil {
		t.Fatal(err)
	}
	ctx := authenticatedContext(evidence)
	interceptor := UnaryServerInterceptor(registry)
	called := false
	_, err := interceptor(ctx, "first", &grpc.UnaryServerInfo{}, func(context.Context, any) (any, error) { called = true; return nil, nil })
	if err != nil || !called {
		t.Fatalf("first RPC should authenticate: called=%v err=%v", called, err)
	}
	if err := registry.Revoke(reg.ID); err != nil {
		t.Fatal(err)
	}
	called = false
	_, err = interceptor(ctx, "second", &grpc.UnaryServerInfo{}, func(context.Context, any) (any, error) { called = true; return nil, nil })
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated after revoke, got %v", err)
	}
	if called {
		t.Fatal("handler ran after registration revocation")
	}
}

func TestUnaryInterceptorFailsClosedWithoutTrustedPeerEvidence(t *testing.T) {
	registry := identity.NewRegistry()
	interceptor := UnaryServerInterceptor(registry)
	for _, ctx := range []context.Context{
		context.Background(),
		peer.NewContext(context.Background(), &peer.Peer{}),
		peer.NewContext(context.Background(), &peer.Peer{AuthInfo: fakeAuthInfo{}}),
	} {
		called := false
		_, err := interceptor(ctx, nil, &grpc.UnaryServerInfo{}, func(context.Context, any) (any, error) { called = true; return nil, nil })
		if status.Code(err) != codes.Unauthenticated {
			t.Fatalf("expected Unauthenticated, got %v", err)
		}
		if called {
			t.Fatal("handler ran without trusted peer evidence")
		}
	}
}

func TestServerHandshakeRequiresUnixSocketAndCapturesPeer(t *testing.T) {
	creds := NewUnixPeerCredentials()
	if _, _, err := creds.ServerHandshake(&fakeConn{}); !errors.Is(err, ErrUnixSocketRequired) {
		t.Fatalf("expected Unix socket requirement, got %v", err)
	}
	path := filepath.Join(t.TempDir(), "peer.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan *net.UnixConn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := listener.AcceptUnix()
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- conn
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	select {
	case serverConn := <-accepted:
		defer serverConn.Close()
		_, auth, err := creds.ServerHandshake(serverConn)
		if err != nil {
			t.Fatal(err)
		}
		info, ok := auth.(unixPeerAuthInfo)
		if !ok {
			t.Fatalf("unexpected auth info type %T", auth)
		}
		if info.evidence.PID <= 0 || info.evidence.ExecutableSHA256 == "" {
			t.Fatalf("incomplete peer evidence: %+v", info.evidence)
		}
	case err := <-acceptErr:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

type fakeAuthInfo struct{}

func (fakeAuthInfo) AuthType() string { return "fake" }

type fakeConn struct{}

func (*fakeConn) Read([]byte) (int, error)         { return 0, net.ErrClosed }
func (*fakeConn) Write([]byte) (int, error)        { return 0, net.ErrClosed }
func (*fakeConn) Close() error                     { return nil }
func (*fakeConn) LocalAddr() net.Addr              { return &net.UnixAddr{Name: "local", Net: "unix"} }
func (*fakeConn) RemoteAddr() net.Addr             { return &net.UnixAddr{Name: "remote", Net: "unix"} }
func (*fakeConn) SetDeadline(time.Time) error      { return nil }
func (*fakeConn) SetReadDeadline(time.Time) error  { return nil }
func (*fakeConn) SetWriteDeadline(time.Time) error { return nil }
