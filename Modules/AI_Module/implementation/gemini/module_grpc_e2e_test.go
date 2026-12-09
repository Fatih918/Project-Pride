package gemini

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/genai"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/anypb"

	"pride-ai-module/configuration"
	executioncontract "pride-ai-module/contracts/execution"
	"pride-ai-module/credential"
	"pride-ai-module/execution"
	"pride-ai-module/implementation"
	aiv1 "pride-ai-module/proto"
	"pride-ai-module/provider"
	"pride-ai-module/selection"
	moduleserver "pride-ai-module/server"
)

// TestGeminiExecutionThroughModuleGRPC verifies the complete AI Module-side
// request path: gRPC transport -> executor -> selected configuration ->
// credential resolver -> Gemini adapter/cache -> concrete Gemini provider.
// The provider's external API client is deterministic and fake; live API
// behavior remains covered by TestGeminiLiveAPIThroughExecutor.
func TestGeminiExecutionThroughModuleGRPC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	configurationStore, err := configuration.NewSQLiteStore(
		ctx,
		filepath.Join(t.TempDir(), "configuration.db"),
	)
	if err != nil {
		t.Fatalf("create SQLite configuration store: %v", err)
	}
	t.Cleanup(func() {
		if err := configurationStore.Close(); err != nil {
			t.Errorf("close SQLite configuration store: %v", err)
		}
	})

	credentialStore, credentialDB, err := credential.NewSQLiteEncryptedStore(
		ctx,
		filepath.Join(t.TempDir(), "credentials.db"),
		fullE2EKeySource{},
	)
	if err != nil {
		t.Fatalf("create encrypted credential store: %v", err)
	}
	t.Cleanup(func() {
		if err := credentialDB.Close(); err != nil {
			t.Errorf("close credential database: %v", err)
		}
	})

	credentialService := credential.NewService(credentialStore)
	credentialRef, err := credentialService.Create(ctx, []byte(fullE2ECredential))
	if err != nil {
		t.Fatalf("create test credential: %v", err)
	}

	const configurationRef = "gemini.module-grpc-e2e.configuration"
	if err := configurationStore.Create(ctx, configuration.AIConfiguration{
		Ref:               configurationRef,
		Name:              "Gemini Module gRPC E2E",
		Type:              "gemini",
		ImplementationRef: "gemini",
		CredentialRef:     credentialRef,
		Enabled:           true,
		ConnectionParameters: map[string]any{
			ConnectionParameterModel: fullE2EModel,
		},
	}); err != nil {
		t.Fatalf("create AI configuration: %v", err)
	}

	selectionService := selection.NewService(selection.NewMemoryStore())
	if err := selectionService.Select(ctx, configurationRef); err != nil {
		t.Fatalf("select AI configuration: %v", err)
	}

	fakeClient := &fakeContentGenerator{
		response: &genai.GenerateContentResponse{
			Candidates: []*genai.Candidate{{
				Content: &genai.Content{
					Parts: []*genai.Part{{Text: "Gemini Module gRPC path succeeded"}},
				},
			}},
		},
	}

	adapter, err := NewAdapterWithFactory(func(
		factoryContext context.Context,
		executionContext executioncontract.AIExecutionContext,
	) (provider.Provider, error) {
		if err := factoryContext.Err(); err != nil {
			return nil, err
		}
		if string(executionContext.Credential) != fullE2ECredential {
			t.Fatal("provider factory did not receive the resolved credential")
		}
		if executionContext.Configuration.Ref != configurationRef {
			t.Fatalf("configuration ref = %q, want %q",
				executionContext.Configuration.Ref, configurationRef)
		}
		return &RealProvider{client: fakeClient, model: fullE2EModel}, nil
	})
	if err != nil {
		t.Fatalf("create Gemini adapter: %v", err)
	}
	t.Cleanup(func() {
		if err := adapter.Close(); err != nil {
			t.Errorf("close Gemini adapter: %v", err)
		}
	})

	resolver := implementation.NewResolver()
	if err := resolver.Register("gemini", adapter); err != nil {
		t.Fatalf("register Gemini implementation: %v", err)
	}

	executor := execution.NewExecutor(
		configurationStore,
		selectionService,
		resolver,
		credential.NewResolver(credentialService),
	)

	moduleGRPCServer, err := moduleserver.NewGRPCServer(executor, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("create AI Module gRPC server: %v", err)
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- moduleGRPCServer.Serve()
	}()
	t.Cleanup(func() {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shutdownCancel()
		if err := moduleGRPCServer.Shutdown(shutdownCtx); err != nil {
			t.Errorf("shutdown AI Module gRPC server: %v", err)
			moduleGRPCServer.Stop()
		}
		select {
		case err := <-serveErr:
			if err != nil {
				t.Errorf("AI Module gRPC server stopped with error: %v", err)
			}
		default:
		}
	})

	connection, err := grpc.NewClient(
		moduleGRPCServer.Address(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("connect to AI Module gRPC server: %v", err)
	}
	t.Cleanup(func() {
		if err := connection.Close(); err != nil {
			t.Errorf("close AI Module gRPC connection: %v", err)
		}
	})

	input, err := anypb.New(&aiv1.TextGenerateInput{Prompt: "Say hello"})
	if err != nil {
		t.Fatalf("encode text.generate input: %v", err)
	}

	response, err := aiv1.NewAIServiceClient(connection).Execute(ctx, &aiv1.ExecuteRequest{
		RequestId:  "gemini-module-grpc-e2e",
		Capability: CapabilityTextGenerate,
		Input:      input,
	})
	if err != nil {
		t.Fatalf("execute text.generate through AI Module gRPC: %v", err)
	}
	if response == nil {
		t.Fatal("AI Module gRPC returned nil response")
	}
	if response.GetRequestId() != "gemini-module-grpc-e2e" {
		t.Fatalf("request ID = %q, want gemini-module-grpc-e2e", response.GetRequestId())
	}
	if response.GetCapability() != CapabilityTextGenerate {
		t.Fatalf("capability = %q, want %q", response.GetCapability(), CapabilityTextGenerate)
	}
	if response.GetOutput() == nil {
		t.Fatal("AI Module gRPC response output is nil")
	}

	var output aiv1.TextGenerateOutput
	if err := response.GetOutput().UnmarshalTo(&output); err != nil {
		t.Fatalf("decode text.generate output: %v", err)
	}
	if output.GetText() != "Gemini Module gRPC path succeeded" {
		t.Fatalf("output text = %q", output.GetText())
	}
	if fakeClient.gotModel != fullE2EModel {
		t.Fatalf("Gemini model = %q, want %q", fakeClient.gotModel, fullE2EModel)
	}
	if len(fakeClient.gotContents) != 1 ||
		len(fakeClient.gotContents[0].Parts) != 1 ||
		fakeClient.gotContents[0].Parts[0].Text != "Say hello" {
		t.Fatal("Gemini provider did not receive the expected prompt")
	}
}
