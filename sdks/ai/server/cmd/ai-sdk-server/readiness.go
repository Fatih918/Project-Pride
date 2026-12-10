package main

import (
	"context"

	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

const aiServiceHealthName = "pride.ai.v1.AIService"

type moduleConnectionStateWatcher interface {
	Connect()
	GetState() connectivity.State
	WaitForStateChange(context.Context, connectivity.State) bool
}

// watchModuleReadiness reports the AI service as ready only while the
// downstream AI Module channel is connected and in the READY state.
// The empty service name remains a process-liveness signal.
func watchModuleReadiness(
	ctx context.Context,
	connection moduleConnectionStateWatcher,
	healthServer *health.Server,
) {
	defer healthServer.SetServingStatus(
		aiServiceHealthName,
		healthpb.HealthCheckResponse_NOT_SERVING,
	)

	connection.Connect()

	for {
		state := connection.GetState()
		if state == connectivity.Ready {
			healthServer.SetServingStatus(
				aiServiceHealthName,
				healthpb.HealthCheckResponse_SERVING,
			)
		} else {
			healthServer.SetServingStatus(
				aiServiceHealthName,
				healthpb.HealthCheckResponse_NOT_SERVING,
			)
		}

		if state == connectivity.Shutdown {
			return
		}

		if !connection.WaitForStateChange(ctx, state) {
			return
		}
	}
}
