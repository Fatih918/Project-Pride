// Package credentialtransport binds Linux Unix-socket peer evidence to
// every gRPC request in the Host credential lifecycle.
package credentialtransport

import (
	"context"
	"errors"
	"net"

	"pride-host/credentialkeys"
	"pride-host/identity"
	"pride-host/ipc"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

const authType = "pride-linux-unix-peercred"

var (
	ErrUnixSocketRequired = errors.New("credential transport requires a Linux Unix-domain socket")
	ErrPeerAuthentication = errors.New("credential transport peer authentication failed")
)

type unixPeerAuthInfo struct{ evidence ipc.PeerEvidence }

func (unixPeerAuthInfo) AuthType() string { return authType }

// NewUnixPeerCredentials returns server-only transport credentials. The
// listener ACL and kernel SO_PEERCRED provide the local transport boundary;
// interceptors below must also be installed on the gRPC server.
func NewUnixPeerCredentials() credentials.TransportCredentials { return unixPeerCredentials{} }

type unixPeerCredentials struct{}

func (unixPeerCredentials) ClientHandshake(context.Context, string, net.Conn) (net.Conn, credentials.AuthInfo, error) {
	return nil, nil, errors.New("Unix peer credentials are server-only")
}

// ServerHandshake follows grpc/credentials.TransportCredentials' net.Conn-only
// server handshake contract. Cancellation is managed by the gRPC server and
// connection lifecycle; peer evidence is captured synchronously here.
func (unixPeerCredentials) ServerHandshake(conn net.Conn) (net.Conn, credentials.AuthInfo, error) {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, nil, ErrUnixSocketRequired
	}
	evidence, err := ipc.CaptureUnixPeer(unixConn)
	if err != nil {
		return nil, nil, errors.Join(ErrPeerAuthentication, err)
	}
	return conn, unixPeerAuthInfo{evidence: evidence}, nil
}

func (unixPeerCredentials) Info() credentials.ProtocolInfo {
	return credentials.ProtocolInfo{SecurityProtocol: authType}
}
func (c unixPeerCredentials) Clone() credentials.TransportCredentials { return c }
func (unixPeerCredentials) OverrideServerName(string) error {
	return errors.New("server name override is not supported by Unix peer credentials")
}

type principalContextKey struct{}

// PrincipalFromContext returns the Host-resolved principal. It is available
// only after a credentialtransport interceptor has authenticated the RPC.
func PrincipalFromContext(ctx context.Context) (credentialkeys.Principal, bool) {
	principal, ok := ctx.Value(principalContextKey{}).(credentialkeys.Principal)
	return principal, ok
}

// UnaryServerInterceptor re-resolves peer evidence for every unary RPC so
// revocation takes effect even on an already-open connection.
func UnaryServerInterceptor(registry *identity.Registry) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		principal, err := resolvePrincipal(ctx, registry)
		if err != nil {
			return nil, status.Error(codes.Unauthenticated, "Host workload authentication failed")
		}
		return handler(context.WithValue(ctx, principalContextKey{}, principal), req)
	}
}

// StreamServerInterceptor applies identical per-RPC resolution to streaming
// methods, so future handlers cannot bypass the peer-authentication boundary.
func StreamServerInterceptor(registry *identity.Registry) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		principal, err := resolvePrincipal(stream.Context(), registry)
		if err != nil {
			return status.Error(codes.Unauthenticated, "Host workload authentication failed")
		}
		wrapped := &principalServerStream{
			ServerStream: stream,
			ctx:          context.WithValue(stream.Context(), principalContextKey{}, principal),
		}
		return handler(srv, wrapped)
	}
}

func resolvePrincipal(ctx context.Context, registry *identity.Registry) (credentialkeys.Principal, error) {
	if err := ctx.Err(); err != nil {
		return credentialkeys.Principal{}, err
	}
	if registry == nil {
		return credentialkeys.Principal{}, errors.New("Host identity registry is unavailable")
	}
	remote, ok := peer.FromContext(ctx)
	if !ok || remote == nil {
		return credentialkeys.Principal{}, ErrPeerAuthentication
	}
	auth, ok := remote.AuthInfo.(unixPeerAuthInfo)
	if !ok {
		return credentialkeys.Principal{}, ErrPeerAuthentication
	}
	resolved, err := registry.Resolve(auth.evidence)
	if err != nil {
		return credentialkeys.Principal{}, err
	}
	return credentialkeys.Principal{
		RegistrationID: resolved.RegistrationID,
		InstallationID: resolved.InstallationID,
		WorkloadID:     resolved.WorkloadID,
	}, nil
}

type principalServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *principalServerStream) Context() context.Context { return s.ctx }
