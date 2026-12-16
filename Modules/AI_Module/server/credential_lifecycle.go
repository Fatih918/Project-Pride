package server

import (
	"context"
	"fmt"
	"net"

	"pride-ai-module/configuration"
	credentiallifecycle "pride-ai-module/credentiallifecycle"
	aimanagement "pride-ai-module/management"
	aimanagementpb "pride-ai-module/pride/ai/management/v1"
	credentiallifecyclepb "pride-ai-module/pride/credentials/v1"

	"google.golang.org/grpc"
	grpcsecurity "pride-ai-module/transport/grpc"
)

type CredentialLifecycleGRPCServer struct {
	server   *grpc.Server
	listener net.Listener
}

// NewCredentialLifecycleGRPCServer requires non-nil transport credentials.
// It intentionally cannot be started in plaintext or insecure-local mode.
// Both private Host-to-Module services share this dedicated listener so the
// exact Host SPIFFE identity policy cannot be bypassed by a second endpoint.
func NewCredentialLifecycleGRPCServer(
	service *credentiallifecycle.PayloadService,
	configurations aimanagement.ConfigurationReader,
	manager aimanagement.ConfigurationManager,
	address string,
	transportCredentials *grpcsecurity.LifecycleTransportCredentials,
) (*CredentialLifecycleGRPCServer, error) {
	if service == nil {
		return nil, fmt.Errorf("credential lifecycle service must not be nil")
	}
	if configurations == nil {
		return nil, fmt.Errorf("AI configuration reader must not be nil")
	}
	if manager == nil {
		return nil, fmt.Errorf("AI configuration manager must not be nil")
	}
	if address == "" {
		return nil, fmt.Errorf("credential lifecycle address must not be empty")
	}
	host, _, splitErr := net.SplitHostPort(address)
	if splitErr != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return nil, fmt.Errorf("credential lifecycle listener must bind to an explicit loopback IP, got %q", address)
	}
	if transportCredentials == nil || transportCredentials.GRPCCredentials() == nil {
		return nil, fmt.Errorf("credential lifecycle mTLS credentials must come from the lifecycle security policy")
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, fmt.Errorf("listen for Host credential lifecycle on %s: %w", address, err)
	}
	grpcServer := grpc.NewServer(
		grpc.Creds(transportCredentials.GRPCCredentials()),
		grpc.MaxRecvMsgSize(16<<10),
		grpc.MaxSendMsgSize(1<<20),
		grpc.MaxHeaderListSize(4<<10),
	)
	handler, err := credentiallifecycle.NewGRPCServer(service)
	if err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("create Host credential lifecycle handler: %w", err)
	}
	credentiallifecyclepb.RegisterCredentialLifecycleServiceServer(grpcServer, handler)
	aimanagementpb.RegisterManagementControlPlaneServiceServer(grpcServer, aimanagement.NewGRPCServer(configurations, manager))
	return &CredentialLifecycleGRPCServer{server: grpcServer, listener: listener}, nil
}

func (s *CredentialLifecycleGRPCServer) Serve() error {
	if s == nil || s.server == nil || s.listener == nil {
		return fmt.Errorf("credential lifecycle gRPC server is unavailable")
	}
	return s.server.Serve(s.listener)
}

func (s *CredentialLifecycleGRPCServer) Address() string {
	if s == nil || s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

func (s *CredentialLifecycleGRPCServer) Shutdown(ctx context.Context) error {
	if s == nil || s.server == nil {
		return nil
	}
	if ctx == nil {
		return fmt.Errorf("context must not be nil")
	}
	done := make(chan struct{})
	go func() {
		s.server.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		s.server.Stop()
		return ctx.Err()
	}
}

func (s *CredentialLifecycleGRPCServer) Stop() {
	if s != nil && s.server != nil {
		s.server.Stop()
	}
}

// Ensure the concrete SQLite and memory stores remain usable through the
// read-only management boundary without widening ConfigurationStore writes.
var _ aimanagement.ConfigurationReader = (*configuration.SQLiteStore)(nil)
var _ aimanagement.ConfigurationReader = (*configuration.MemoryStore)(nil)
var _ aimanagement.ConfigurationManager = (*configuration.ConfigurationService)(nil)
