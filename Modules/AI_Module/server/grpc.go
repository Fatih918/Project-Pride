package server

import (
	"context"
	"fmt"
	"net"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"pride-ai-module/execution"
	aiv1 "pride-ai-module/proto"
	grpcadapter "pride-ai-module/transport/grpc"

	"google.golang.org/grpc"
)

const (
	aiServiceHealthName       = "pride.ai.v1.AIService"
	maxAIRequestMessageSize   = 1 << 20
	maxAIResponseMessageSize  = 4 << 20
	maxAIHeaderListSize       = 16 << 10
)

type GRPCServer struct {
	server       *grpc.Server
	listener     net.Listener
	healthServer *health.Server
}

func NewGRPCServer(
	executor *execution.Executor,
	address string,
) (*GRPCServer, error) {
	return NewGRPCServerWithCredentials(executor, address, nil)
}

// NewGRPCServerWithCredentials creates the AI Module gRPC server with the
// supplied transport credentials. A nil credential is reserved for explicit
// local-development and in-process test compositions.
func NewGRPCServerWithCredentials(
	executor *execution.Executor,
	address string,
	transportCredentials credentials.TransportCredentials,
) (*GRPCServer, error) {
	if executor == nil {
		return nil, fmt.Errorf(
			"executor must not be nil",
		)
	}

	if address == "" {
		return nil, fmt.Errorf(
			"server address must not be empty",
		)
	}

	listener, err := net.Listen(
		"tcp",
		address,
	)
	if err != nil {
		return nil, fmt.Errorf(
			"listen on %s: %w",
			address,
			err,
		)
	}

	serverOptions := make([]grpc.ServerOption, 0, 4)
	if transportCredentials != nil {
		serverOptions = append(serverOptions, grpc.Creds(transportCredentials))
	}
	serverOptions = append(
		serverOptions,
		grpc.MaxRecvMsgSize(maxAIRequestMessageSize),
		grpc.MaxSendMsgSize(maxAIResponseMessageSize),
		grpc.MaxHeaderListSize(maxAIHeaderListSize),
	)
	grpcServer := grpc.NewServer(serverOptions...)

	aiServer := grpcadapter.NewServer(
		executor,
	)

	aiv1.RegisterAIServiceServer(
		grpcServer,
		aiServer,
	)

	healthServer := health.NewServer()
	healthServer.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus(aiServiceHealthName, healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(grpcServer, healthServer)

	return &GRPCServer{
		server:       grpcServer,
		listener:     listener,
		healthServer: healthServer,
	}, nil
}

func (s *GRPCServer) Serve() error {
	if s == nil {
		return fmt.Errorf(
			"grpc server must not be nil",
		)
	}

	return s.server.Serve(
		s.listener,
	)
}

func (s *GRPCServer) Address() string {
	if s == nil || s.listener == nil {
		return ""
	}

	return s.listener.Addr().String()
}

func (s *GRPCServer) Shutdown(
	ctx context.Context,
) error {
	if s == nil || s.server == nil {
		return nil
	}

	if ctx == nil {
		return fmt.Errorf(
			"context must not be nil",
		)
	}

	if s.healthServer != nil {
		s.healthServer.Shutdown()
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

func (s *GRPCServer) Stop() {
	if s == nil || s.server == nil {
		return
	}

	if s.healthServer != nil {
		s.healthServer.Shutdown()
	}
	s.server.Stop()
}

func (s *GRPCServer) ListenerAddr() net.Addr {
	if s == nil || s.listener == nil {
		return nil
	}

	return s.listener.Addr()
}
