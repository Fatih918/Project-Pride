package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	aiv1 "pride-ai-sdk/proto"
	"pride-ai-sdk/server/internal/execution"
	aiservice "pride-ai-sdk/server/internal/service/ai"
	grpcclient "pride-ai-sdk/server/internal/transport/grpc"

	"google.golang.org/grpc"
)

const (
	defaultSDKServerAddress      = "127.0.0.1:50051"
	defaultAIModuleAddress       = "127.0.0.1:50052"
	sdkServerShutdownTimeout     = 5 * time.Second
)

func main() {
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	aiModuleAddress := os.Getenv("PRIDE_AI_MODULE_ADDR")
	if aiModuleAddress == "" {
		aiModuleAddress = defaultAIModuleAddress
	}

	sdkServerAddress := os.Getenv("PRIDE_AI_SDK_ADDR")
	if sdkServerAddress == "" {
		sdkServerAddress = defaultSDKServerAddress
	}

	moduleTransportCredentials, err := grpcclient.ModuleTransportCredentialsFromEnv(aiModuleAddress)
	if err != nil {
		return fmt.Errorf("configure AI Module transport security: %w", err)
	}

	moduleConn, err := grpc.NewClient(
		aiModuleAddress,
		grpc.WithTransportCredentials(moduleTransportCredentials),
	)
	if err != nil {
		return fmt.Errorf("create AI Module connection: %w", err)
	}
	defer moduleConn.Close()

	aiModuleClient := aiv1.NewAIServiceClient(moduleConn)
	aiClient := grpcclient.NewGRPCAIClient(aiModuleClient)
	executor := execution.NewExecutor(aiClient)
	aiService := aiservice.NewService(executor)

	sdkTransportCredentials, err := grpcclient.SDKServerTransportCredentialsFromEnv(sdkServerAddress)
	if err != nil {
		return fmt.Errorf("configure AI SDK ingress security: %w", err)
	}

	listener, err := net.Listen("tcp", sdkServerAddress)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", sdkServerAddress, err)
	}

	serverOptions := make([]grpc.ServerOption, 0, 1)
	if sdkTransportCredentials != nil {
		serverOptions = append(serverOptions, grpc.Creds(sdkTransportCredentials))
	}
	grpcServer := grpc.NewServer(serverOptions...)

	aiv1.RegisterAIServiceServer(grpcServer, aiService)

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- grpcServer.Serve(listener)
	}()

	log.Printf("PRIDE AI SDK Server listening on %s", listener.Addr())
	log.Printf("PRIDE AI SDK connected to AI Module at %s", aiModuleAddress)

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(
			context.Background(),
			sdkServerShutdownTimeout,
		)
		defer cancel()

		if err := shutdownGRPCServer(shutdownCtx, grpcServer); err != nil {
			return fmt.Errorf("gracefully stop AI SDK gRPC server: %w", err)
		}

		log.Printf("PRIDE AI SDK Server stopped")
		return nil

	case err := <-serveErr:
		if err != nil && err != grpc.ErrServerStopped {
			return fmt.Errorf("AI SDK gRPC server stopped: %w", err)
		}
		return nil
	}
}
