package main

import (
	"context"
	"fmt"
)

type grpcServerStopper interface {
	GracefulStop()
	Stop()
}

func shutdownGRPCServer(ctx context.Context, server grpcServerStopper) error {
	if ctx == nil {
		return fmt.Errorf("shutdown context must not be nil")
	}
	if server == nil {
		return fmt.Errorf("gRPC server must not be nil")
	}

	done := make(chan struct{})
	go func() {
		server.GracefulStop()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		server.Stop()
		<-done
		return ctx.Err()
	}
}
