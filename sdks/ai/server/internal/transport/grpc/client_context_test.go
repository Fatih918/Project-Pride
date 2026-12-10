package grpc

import (
	"context"
	"testing"

	aiv1 "pride-ai-sdk/proto"
	executioncontract "pride-ai-sdk/server/internal/contracts/execution"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/anypb"
)

type contextCaptureAIServiceClient struct {
	received context.Context
}

func (c *contextCaptureAIServiceClient) Execute(
	ctx context.Context,
	_ *aiv1.ExecuteRequest,
	_ ...grpc.CallOption,
) (*aiv1.ExecuteResponse, error) {
	c.received = ctx
	return nil, status.Error(codes.Canceled, "request canceled")
}

func TestGRPCAIClientPropagatesCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	downstream := &contextCaptureAIServiceClient{}
	client := NewGRPCAIClient(downstream)

	_, _ = client.Execute(ctx, executioncontract.AIExecutionRequest{
		RequestID:  "cancel-test",
		Capability: "text.generate",
		Input: &anypb.Any{
			TypeUrl: "type.googleapis.com/pride.ai.v1.TextGenerateInput",
			Value:   []byte{1},
		},
	})

	if downstream.received != ctx {
		t.Fatal("downstream Execute() did not receive the caller context")
	}

	if downstream.received.Err() != context.Canceled {
		t.Fatalf(
			"downstream context error = %v, want %v",
			downstream.received.Err(),
			context.Canceled,
		)
	}
}
