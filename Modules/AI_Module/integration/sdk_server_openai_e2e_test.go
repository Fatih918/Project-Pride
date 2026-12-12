package integration

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/types/known/anypb"

	"pride-ai-module/configuration"
	"pride-ai-module/credential"
	"pride-ai-module/execution"
	"pride-ai-module/implementation"
	"pride-ai-module/implementation/openai"
	aiv1 "pride-ai-module/proto"
	"pride-ai-module/selection"
	"pride-ai-module/server"
	grpcsecurity "pride-ai-module/transport/grpc"
)

func TestSDKServerToAIModuleOpenAIResponsesE2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()

	const (
		apiKey = "sk-test-openai-e2e-secret"
		model  = "gpt-test-model"
		prompt = "Say hello through the Responses API"
	)
	var apiCalls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
			t.Errorf("OpenAI request = %s %s, want POST /v1/responses", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+apiKey {
			t.Errorf("OpenAI Authorization header was not set correctly")
		}
		var request struct {
			Model string `json:"model"`
			Input string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode OpenAI request: %v", err)
		}
		if request.Model != model || request.Input != prompt {
			t.Errorf("OpenAI request payload = %#v", request)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"E2E response from OpenAI Responses API"}]}]}`))
	}))
	defer api.Close()

	configurationStore := configuration.NewMemoryStore()
	credentialService := credential.NewService(credential.NewMemoryStore())
	configurationService := configuration.NewConfigurationService(configurationStore, credentialService)
	created, err := configurationService.Create(ctx, configuration.CreateConfigurationRequest{
		Name: "OpenAI E2E",
		Type: "remote",
		ImplementationRef: "openai",
		ConnectionParameters: map[string]any{
			openai.ConnectionParameterModel: model,
			openai.ConnectionParameterEndpoint: api.URL,
		},
		Secret: []byte(apiKey),
	})
	if err != nil {
		t.Fatalf("create OpenAI configuration: %v", err)
	}
	if err := configurationStore.Select(ctx, created.Ref); err != nil {
		t.Fatalf("select OpenAI configuration: %v", err)
	}

	selector := selection.NewService(selection.NewConfigurationStoreAdapter(configurationStore))
	resolver := implementation.NewResolver()
	openaiAdapter, err := openai.NewAdapterWithFactory(openai.NewRealProviderFactory())
	if err != nil {
		t.Fatalf("create OpenAI adapter: %v", err)
	}
	if err := resolver.Register("openai", openaiAdapter); err != nil {
		t.Fatalf("register OpenAI adapter: %v", err)
	}
	moduleExecutor := execution.NewExecutor(
		configurationStore,
		selector,
		resolver,
		execution.NewCredentialServiceResolver(credentialService),
	)

	caFile, moduleCertFile, moduleKeyFile, sdkClientCertFile, sdkClientKeyFile, sdkServerCertFile, sdkServerKeyFile, hostCertFile, hostKeyFile := createTestMTLSMaterial(t)
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", "mtls")
	t.Setenv("PRIDE_AI_MODULE_TLS_CERT_FILE", moduleCertFile)
	t.Setenv("PRIDE_AI_MODULE_TLS_KEY_FILE", moduleKeyFile)
	t.Setenv("PRIDE_AI_MODULE_TLS_CLIENT_CA_FILE", caFile)
	t.Setenv("PRIDE_AI_MODULE_ALLOWED_CLIENT_SPIFFE_ID", "spiffe://pride.test/service/ai-sdk-server")

	moduleCredentials, err := grpcsecurity.ServerTransportCredentialsFromEnv()
	if err != nil {
		t.Fatalf("load Module mTLS credentials: %v", err)
	}
	moduleServer, err := server.NewGRPCServerWithCredentials(moduleExecutor, "127.0.0.1:0", moduleCredentials)
	if err != nil {
		t.Fatalf("create AI Module gRPC server: %v", err)
	}
	moduleServeErr := make(chan error, 1)
	go func() { moduleServeErr <- moduleServer.Serve() }()
	t.Cleanup(func() {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		if err := moduleServer.Shutdown(shutdownCtx); err != nil {
			t.Errorf("shutdown AI Module gRPC server: %v", err)
		}
		select {
		case err := <-moduleServeErr:
			if err != nil {
				t.Errorf("AI Module gRPC server returned error: %v", err)
			}
		case <-time.After(time.Second):
			t.Error("AI Module gRPC server did not stop after shutdown")
		}
	})

	repository := repositoryRoot(t)
	sdkDirectory := filepath.Join(repository, "sdks", "ai")
	sdkBinary := filepath.Join(t.TempDir(), sdkServerBinaryName())
	buildCtx, buildCancel := context.WithTimeout(ctx, sdkBuildTimeout)
	defer buildCancel()
	build := exec.CommandContext(buildCtx, "go", "build", "-o", sdkBinary, "./server/cmd/ai-sdk-server")
	build.Dir = sdkDirectory
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build AI SDK server: %v\n%s", err, output)
	}

	sdkAddress := reserveTCPAddress(t)
	sdkCommand := exec.CommandContext(ctx, sdkBinary)
	sdkCommand.Dir = sdkDirectory
	sdkCommand.Env = setEnvironment(sdkProcessEnvironment(), map[string]string{
		"PRIDE_AI_MODULE_ADDR":                  moduleServer.Address(),
		"PRIDE_AI_SDK_ADDR":                     sdkAddress,
		"PRIDE_AI_TRANSPORT_MODE":               "mtls",
		"PRIDE_AI_MODULE_TLS_CA_FILE":           caFile,
		"PRIDE_AI_MODULE_TLS_CLIENT_CERT_FILE":  sdkClientCertFile,
		"PRIDE_AI_MODULE_TLS_CLIENT_KEY_FILE":   sdkClientKeyFile,
		"PRIDE_AI_SDK_TLS_CERT_FILE":            sdkServerCertFile,
		"PRIDE_AI_SDK_TLS_KEY_FILE":             sdkServerKeyFile,
		"PRIDE_AI_SDK_TLS_CLIENT_CA_FILE":       caFile,
		"PRIDE_AI_SDK_ALLOWED_CLIENT_SPIFFE_ID": "spiffe://pride.test/service/pride-host",
	})
	stdout, err := sdkCommand.StdoutPipe()
	if err != nil {
		t.Fatalf("create SDK stdout pipe: %v", err)
	}
	stderr, err := sdkCommand.StderrPipe()
	if err != nil {
		t.Fatalf("create SDK stderr pipe: %v", err)
	}
	logProcessOutput(t, "AI-SDK-OPENAI", stdout)
	logProcessOutput(t, "AI-SDK-OPENAI STDERR", stderr)
	if err := sdkCommand.Start(); err != nil {
		t.Fatalf("start AI SDK server: %v", err)
	}
	t.Cleanup(func() { stopProcess(sdkCommand) })

	caPEM, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatalf("read test CA: %v", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		t.Fatal("test CA bundle contains no valid certificates")
	}
	hostCertificate, err := tls.LoadX509KeyPair(hostCertFile, hostKeyFile)
	if err != nil {
		t.Fatalf("load Host caller certificate: %v", err)
	}
	clientCredentials := credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs: roots,
		Certificates: []tls.Certificate{hostCertificate},
	})
	waitForGRPCServer(t, ctx, sdkAddress, sdkReadyTimeout, clientCredentials)

	connection, err := grpc.NewClient(sdkAddress, grpc.WithTransportCredentials(clientCredentials))
	if err != nil {
		t.Fatalf("connect to public AI SDK server: %v", err)
	}
	t.Cleanup(func() { _ = connection.Close() })

	input, err := anypb.New(&aiv1.TextGenerateInput{Prompt: prompt})
	if err != nil {
		t.Fatalf("pack text.generate input: %v", err)
	}
	response, err := aiv1.NewAIServiceClient(connection).Execute(ctx, &aiv1.ExecuteRequest{
		RequestId: "sdk-module-openai-e2e-001",
		Capability: "text.generate",
		Input: input,
	})
	if err != nil {
		t.Fatalf("public SDK Execute failed: %v", err)
	}
	if response.GetOutput() == nil || response.GetMetadata() == nil {
		t.Fatal("public SDK returned missing output or metadata")
	}
	var output aiv1.TextGenerateOutput
	if err := response.GetOutput().UnmarshalTo(&output); err != nil {
		t.Fatalf("unpack text.generate output: %v", err)
	}
	if output.GetText() != "E2E response from OpenAI Responses API" {
		t.Fatalf("generated text = %q", output.GetText())
	}
	metadata := response.GetMetadata().AsMap()
	if metadata["provider"] != "openai" || metadata["model"] != model {
		t.Fatalf("provider metadata = %#v", metadata)
	}
	if calls := apiCalls.Load(); calls != 1 {
		t.Fatalf("OpenAI API calls = %d, want 1", calls)
	}
}
