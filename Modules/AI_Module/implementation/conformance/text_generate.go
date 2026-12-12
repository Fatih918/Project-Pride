package conformance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	prideerrors "pride-ai-module/errors"
	aiv1 "pride-ai-module/proto"
	"pride-ai-module/provider"
)

const (
	CapabilityTextGenerate = "text.generate"
	testRequestID          = "conformance-request"
	testPrompt             = "Write a concise greeting."
)

// ProviderFactory creates an isolated provider instance for one conformance
// subtest. The suite closes providers that implement io.Closer.
type ProviderFactory func(t *testing.T) provider.Provider

// RunTextGenerate applies the same Generation v1 contract cases to every
// concrete provider. Provider-specific HTTP/SDK behavior remains covered by
// the provider package's focused tests.
func RunTextGenerate(
	t *testing.T,
	providerName string,
	model string,
	newProvider ProviderFactory,
) {
	t.Helper()
	if newProvider == nil {
		t.Fatal("provider factory must not be nil")
	}

	newIsolatedProvider := func(t *testing.T) provider.Provider {
		t.Helper()
		instance := newProvider(t)
		if instance == nil {
			t.Fatal("provider factory returned nil")
		}
		if closer, ok := instance.(io.Closer); ok {
			t.Cleanup(func() {
				if err := closer.Close(); err != nil {
					t.Errorf("close provider: %v", err)
				}
			})
		}
		return instance
	}

	t.Run("valid request returns canonical output and metadata", func(t *testing.T) {
		instance := newIsolatedProvider(t)
		input := mustTextInput(t, testPrompt)
		response, err := instance.Execute(context.Background(), provider.Request{
			Capability: CapabilityTextGenerate,
			Input:      input,
		})
		if err != nil {
			t.Fatalf("Execute returned error: %v", err)
		}

		output, ok := response.Output.(*aiv1.TextGenerateOutput)
		if !ok {
			t.Fatalf("output type = %T, want *TextGenerateOutput", response.Output)
		}
		if strings.TrimSpace(output.GetText()) == "" {
			t.Fatal("successful generation returned empty text")
		}
		if response.Metadata["provider"] != providerName {
			t.Fatalf("provider metadata = %v, want %q", response.Metadata["provider"], providerName)
		}
		if response.Metadata["model"] != model {
			t.Fatalf("model metadata = %v, want %q", response.Metadata["model"], model)
		}
	})

	t.Run("rejects invalid Any payloads as invalid request", func(t *testing.T) {
		wrongMessage, err := anypb.New(wrapperspb.String("not TextGenerateInput"))
		if err != nil {
			t.Fatal(err)
		}
		tests := []struct {
			name  string
			input any
		}{
			{name: "nil input", input: nil},
			{name: "non Any input", input: "not protobuf"},
			{name: "wrong protobuf type URL", input: wrongMessage},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				instance := newIsolatedProvider(t)
				_, err := instance.Execute(context.Background(), provider.Request{
					Capability: CapabilityTextGenerate,
					Input:      test.input,
				})
				assertErrorCode(t, err, prideerrors.CodeInvalidRequest)
			})
		}
	})

	t.Run("rejects empty and whitespace prompts as invalid request", func(t *testing.T) {
		for _, prompt := range []string{"", "   \t\n"} {
			t.Run(fmt.Sprintf("prompt_%q", prompt), func(t *testing.T) {
				instance := newIsolatedProvider(t)
				_, err := instance.Execute(context.Background(), provider.Request{
					Capability: CapabilityTextGenerate,
					Input:      mustTextInput(t, prompt),
				})
				assertErrorCode(t, err, prideerrors.CodeInvalidRequest)
			})
		}
	})

	t.Run("rejects unsupported capability with stable code", func(t *testing.T) {
		instance := newIsolatedProvider(t)
		_, err := instance.Execute(context.Background(), provider.Request{
			Capability: "embedding.generate",
		})
		assertErrorCode(t, err, prideerrors.CodeCapabilityUnsupported)
	})

	t.Run("honors an already cancelled context", func(t *testing.T) {
		instance := newIsolatedProvider(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := instance.Execute(ctx, provider.Request{
			Capability: CapabilityTextGenerate,
			Input:      mustTextInput(t, testPrompt),
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	})
}

func mustTextInput(t *testing.T, prompt string) *anypb.Any {
	t.Helper()
	input, err := anypb.New(&aiv1.TextGenerateInput{Prompt: prompt})
	if err != nil {
		t.Fatalf("create TextGenerateInput: %v", err)
	}
	return input
}

func assertErrorCode(t *testing.T, err error, want prideerrors.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %s, got nil", want)
	}
	var standardized *prideerrors.Error
	if !errors.As(err, &standardized) {
		t.Fatalf("error type = %T, want *prideerrors.Error: %v", err, err)
	}
	if standardized.Code != want {
		t.Fatalf("error code = %q, want %q", standardized.Code, want)
	}
}

// Compile-time check that the canonical output remains a protobuf message.
var _ proto.Message = (*aiv1.TextGenerateOutput)(nil)
