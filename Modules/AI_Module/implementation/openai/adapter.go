package openai

import (
	"context"
	"fmt"
	"io"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"

	"pride-ai-module/contracts/execution"
	"pride-ai-module/implementation/adaptererrors"
	"pride-ai-module/provider"
)

type ProviderFactory func(
	ctx context.Context,
	executionContext execution.AIExecutionContext,
) (provider.Provider, error)

type Adapter struct {
	provider        provider.Provider
	providerFactory ProviderFactory
}

func NewAdapter(p provider.Provider) (*Adapter, error) {
	if p == nil {
		return nil, fmt.Errorf("OpenAI adapter provider must not be nil")
	}
	return &Adapter{provider: p}, nil
}

// NewAdapterWithFactory creates an adapter that resolves a short-lived provider
// from the effective configuration and credential for each execution.
func NewAdapterWithFactory(factory ProviderFactory) (*Adapter, error) {
	if factory == nil {
		return nil, fmt.Errorf("OpenAI adapter provider factory must not be nil")
	}
	return &Adapter{providerFactory: factory}, nil
}

func (a *Adapter) Execute(
	ctx context.Context,
	request execution.AIExecutionRequest,
	executionContext execution.AIExecutionContext,
) (result execution.AIExecutionResult, err error) {
	if a == nil {
		return execution.AIExecutionResult{}, fmt.Errorf("OpenAI adapter must not be nil")
	}
	if ctx == nil {
		return execution.AIExecutionResult{}, fmt.Errorf("OpenAI adapter context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return execution.AIExecutionResult{}, adaptererrors.Execution(err, "OpenAI", request.RequestID)
	}
	if a.provider == nil && a.providerFactory == nil {
		return execution.AIExecutionResult{}, adaptererrors.Resolution(
			fmt.Errorf("OpenAI adapter provider must not be nil"),
			"OpenAI",
			request.RequestID,
		)
	}

	p := a.provider
	if a.providerFactory != nil {
		p, err = a.providerFactory(ctx, executionContext)
		if err != nil {
			return execution.AIExecutionResult{}, adaptererrors.Resolution(err, "OpenAI", request.RequestID)
		}
		if p == nil {
			return execution.AIExecutionResult{}, adaptererrors.Resolution(
				fmt.Errorf("OpenAI provider factory returned nil provider"),
				"OpenAI",
				request.RequestID,
			)
		}
		if closer, ok := p.(io.Closer); ok {
			defer func() {
				if closeErr := closer.Close(); closeErr != nil && err == nil {
					result = execution.AIExecutionResult{}
					err = adaptererrors.Execution(closeErr, "OpenAI", request.RequestID)
				}
			}()
		}
	}

	providerResponse, err := p.Execute(ctx, provider.Request{
		Capability: request.Capability,
		Input:      request.Input,
		Metadata:   request.Metadata,
	})
	if err != nil {
		return execution.AIExecutionResult{}, adaptererrors.Execution(err, "OpenAI", request.RequestID)
	}

	output, err := normalizeOutput(providerResponse.Output)
	if err != nil {
		return execution.AIExecutionResult{}, adaptererrors.Execution(err, "OpenAI", request.RequestID)
	}

	return execution.AIExecutionResult{
		RequestID:  request.RequestID,
		Capability: request.Capability,
		Output:     output,
		Metadata:   providerResponse.Metadata,
	}, nil
}

func normalizeOutput(output any) (*anypb.Any, error) {
	if output == nil {
		return nil, fmt.Errorf("provider output must not be nil")
	}
	if value, ok := output.(*anypb.Any); ok {
		if value == nil {
			return nil, fmt.Errorf("provider output Any must not be nil")
		}
		return value, nil
	}
	message, ok := output.(proto.Message)
	if !ok {
		return nil, fmt.Errorf("provider output type %T cannot be normalized to protobuf Any", output)
	}
	value, err := anypb.New(message)
	if err != nil {
		return nil, fmt.Errorf("failed to create protobuf Any: %w", err)
	}
	return value, nil
}
