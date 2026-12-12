package openai

import (
	"context"
	"os"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/anypb"

	"pride-ai-module/configuration"
	"pride-ai-module/contracts/execution"
	aiv1 "pride-ai-module/proto"
)

func TestRealProviderLiveAPI(t *testing.T) {
	if os.Getenv("PRIDE_AI_RUN_LIVE_OPENAI") != "1" {
		t.Skip("set PRIDE_AI_RUN_LIVE_OPENAI=1 to call the OpenAI API")
	}
	apiKey := os.Getenv("OPENAI_API_KEY")
	if apiKey == "" {
		t.Fatal("OPENAI_API_KEY is required when live OpenAI acceptance is enabled")
	}
	model := os.Getenv("PRIDE_AI_OPENAI_MODEL")
	if model == "" {
		t.Fatal("PRIDE_AI_OPENAI_MODEL is required when live OpenAI acceptance is enabled")
	}
	parameters := map[string]any{ConnectionParameterModel: model}
	if endpoint := os.Getenv("PRIDE_AI_OPENAI_ENDPOINT"); endpoint != "" {
		parameters[ConnectionParameterEndpoint] = endpoint
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	provider, err := NewRealProvider(ctx, execution.AIExecutionContext{
		Configuration: configuration.AIConfiguration{ConnectionParameters: parameters},
		Credential: []byte(apiKey),
	})
	if err != nil {
		t.Fatalf("create OpenAI provider: %v", err)
	}
	defer provider.Close()

	input, err := anypb.New(&aiv1.TextGenerateInput{
		Prompt: "Reply with exactly: PRIDE OpenAI live acceptance passed.",
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := provider.Execute(ctx, providerRequest(CapabilityTextGenerate, input))
	if err != nil {
		t.Fatalf("execute live OpenAI request: %v", err)
	}
	output, ok := result.Output.(*aiv1.TextGenerateOutput)
	if !ok || output.GetText() == "" {
		t.Fatalf("live OpenAI returned invalid output: %#v", result.Output)
	}
	if result.Metadata["provider"] != "openai" || result.Metadata["model"] != model {
		t.Fatalf("unexpected live provider metadata: %#v", result.Metadata)
	}
	t.Logf("live OpenAI acceptance passed: model=%s generated_chars=%d", model, len(output.GetText()))
}
