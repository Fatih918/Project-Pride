package main

import (
	"log"
	"net"
	"os"

	aiv1 "pride-ai-sdk/proto"
	"pride-ai-sdk/server/internal/execution"
	aiservice "pride-ai-sdk/server/internal/service/ai"
	grpcclient "pride-ai-sdk/server/internal/transport/grpc"

	"google.golang.org/grpc"
	)

const (
	defaultSDKServerAddress = "127.0.0.1:50051"
	defaultAIModuleAddress  = "127.0.0.1:50052"
)

func main() {
	// ------------------------------------------------------------
	// 1. Resolve AI Module address
	// ------------------------------------------------------------

	aiModuleAddress := os.Getenv("PRIDE_AI_MODULE_ADDR")
	if aiModuleAddress == "" {
		aiModuleAddress = defaultAIModuleAddress
	}

	// ------------------------------------------------------------
	// 2. Resolve SDK server address
	// ------------------------------------------------------------

	sdkServerAddress := os.Getenv("PRIDE_AI_SDK_ADDR")
	if sdkServerAddress == "" {
		sdkServerAddress = defaultSDKServerAddress
	}

	// ------------------------------------------------------------
	// 3. Connect SDK → AI Module
	// ------------------------------------------------------------

	moduleTransportCredentials, err := grpcclient.ModuleTransportCredentialsFromEnv(aiModuleAddress)
	if err != nil {
		log.Fatalf("configure AI Module transport security: %v", err)
	}

	moduleConn, err := grpc.NewClient(
		aiModuleAddress,
		grpc.WithTransportCredentials(moduleTransportCredentials),
	)
	if err != nil {
		log.Fatalf(
			"failed to create AI Module connection: %v",
			err,
		)
	}

	defer moduleConn.Close()

	// ------------------------------------------------------------
	// 4. Create AI Module client
	// ------------------------------------------------------------

	aiModuleClient := aiv1.NewAIServiceClient(
		moduleConn,
	)

	// ------------------------------------------------------------
	// 5. Create SDK gRPC client adapter
	// ------------------------------------------------------------

	aiClient := grpcclient.NewGRPCAIClient(
		aiModuleClient,
	)

	// ------------------------------------------------------------
	// 6. Create SDK Executor
	// ------------------------------------------------------------

	executor := execution.NewExecutor(
		aiClient,
	)

	// ------------------------------------------------------------
	// 7. Create SDK AI Service
	// ------------------------------------------------------------

	aiService := aiservice.NewService(
		executor,
	)

	// Configure authenticated SDK ingress before opening the listener.
	// Production mTLS may bind beyond loopback; explicit insecure-local
	// development mode is restricted to loopback by the transport helper.
	sdkTransportCredentials, err := grpcclient.SDKServerTransportCredentialsFromEnv(sdkServerAddress)
	if err != nil {
		log.Fatalf("configure AI SDK ingress security: %v", err)
	}

	// ------------------------------------------------------------
	// 8. Listen for local SDK clients
	// ------------------------------------------------------------

	listener, err := net.Listen(
		"tcp",
		sdkServerAddress,
	)
	if err != nil {
		log.Fatalf(
			"failed to listen on %s: %v",
			sdkServerAddress,
			err,
		)
	}

	// ------------------------------------------------------------
	// 9. Create gRPC server
	// ------------------------------------------------------------

	serverOptions := make([]grpc.ServerOption, 0, 1)
	if sdkTransportCredentials != nil {
		serverOptions = append(serverOptions, grpc.Creds(sdkTransportCredentials))
	}
	grpcServer := grpc.NewServer(serverOptions...)

	aiv1.RegisterAIServiceServer(
		grpcServer,
		aiService,
	)

	// ------------------------------------------------------------
	// 10. Start SDK server
	// ------------------------------------------------------------

	log.Printf(
		"PRIDE AI SDK Server listening on %s",
		sdkServerAddress,
	)

	log.Printf(
		"PRIDE AI SDK connected to AI Module at %s",
		aiModuleAddress,
	)

	if err := grpcServer.Serve(listener); err != nil {
		log.Fatalf(
			"gRPC server stopped: %v",
			err,
		)
	}
}
