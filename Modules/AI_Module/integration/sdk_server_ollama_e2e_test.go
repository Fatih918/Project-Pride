package integration

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/types/known/anypb"

	"pride-ai-module/configuration"
	executioncontract "pride-ai-module/contracts/execution"
	"pride-ai-module/execution"
	"pride-ai-module/implementation"
	"pride-ai-module/implementation/local"
	"pride-ai-module/implementation/ollama"
	aiv1 "pride-ai-module/proto"
	"pride-ai-module/selection"
	"pride-ai-module/provider"
	"pride-ai-module/server"
	grpcsecurity "pride-ai-module/transport/grpc"
)

func TestSDKServerToAIModuleOllamaE2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()

	type ollamaRequest struct {
		Model  string `json:"model"`
		Prompt string `json:"prompt"`
		Stream bool   `json:"stream"`
	}
	requests := make(chan ollamaRequest, 1)
	ollamaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/generate" {
			http.Error(w, "unexpected Ollama request", http.StatusNotFound)
			return
		}
		var request ollamaRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		requests <- request
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"response":"E2E response from Ollama","done":true}`))
	}))
	defer ollamaServer.Close()

	configurationStore := configuration.NewMemoryStore()
	config := configuration.AIConfiguration{
		Ref:               "config-sdk-module-ollama-e2e",
		Name:              "SDK Module Ollama E2E",
		Type:              "local",
		ImplementationRef: "ollama",
		ConnectionParameters: map[string]any{
			ollama.ConnectionParameterModel: "qwen3:1.7b",
			ollama.ConnectionParameterURL:   ollamaServer.URL,
		},
	}
	if err := configurationStore.Create(ctx, config); err != nil {
		t.Fatalf("create AI configuration: %v", err)
	}
	if err := configurationStore.Select(ctx, config.Ref); err != nil {
		t.Fatalf("select AI configuration: %v", err)
	}

	selector := selection.NewService(selection.NewConfigurationStoreAdapter(configurationStore))
	resolver := implementation.NewResolver()
	ollamaAdapter, err := local.NewAdapterWithFactory(
		func(providerCtx context.Context, executionContext executioncontract.AIExecutionContext) (provider.Provider, error) {
			if executionContext.Configuration.ImplementationRef != "ollama" {
				return nil, fmt.Errorf("unexpected implementation: %q", executionContext.Configuration.ImplementationRef)
			}
			return ollama.NewRealProviderFactory()(providerCtx, executionContext)
		},
	)
	if err != nil {
		t.Fatalf("create Ollama adapter: %v", err)
	}
	if err := resolver.Register("ollama", ollamaAdapter); err != nil {
		t.Fatalf("register Ollama adapter: %v", err)
	}

	moduleExecutor := execution.NewExecutor(configurationStore, selector, resolver, nil)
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
	go func() {
		moduleServeErr <- moduleServer.Serve()
	}()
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

	repositoryRoot := repositoryRoot(t)
	sdkDirectory := filepath.Join(repositoryRoot, "sdks", "ai")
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
		t.Fatalf("create AI SDK stdout pipe: %v", err)
	}
	stderr, err := sdkCommand.StderrPipe()
	if err != nil {
		t.Fatalf("create AI SDK stderr pipe: %v", err)
	}
	logProcessOutput(t, "AI-SDK-OLLAMA", stdout)
	logProcessOutput(t, "AI-SDK-OLLAMA STDERR", stderr)
	if err := sdkCommand.Start(); err != nil {
		t.Fatalf("start AI SDK server: %v", err)
	}
	t.Cleanup(func() { stopProcess(sdkCommand) })

	caPEM, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatalf("read E2E CA: %v", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		t.Fatal("E2E CA bundle contains no valid certificates")
	}
	hostCertificate, err := tls.LoadX509KeyPair(hostCertFile, hostKeyFile)
	if err != nil {
		t.Fatalf("load Host caller certificate: %v", err)
	}
	clientCredentials := credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS13,
		RootCAs:      roots,
		Certificates: []tls.Certificate{hostCertificate},
	})
	waitForGRPCServer(t, ctx, sdkAddress, sdkReadyTimeout, clientCredentials)

	connection, err := grpc.NewClient(sdkAddress, grpc.WithTransportCredentials(clientCredentials))
	if err != nil {
		t.Fatalf("connect to public AI SDK server: %v", err)
	}
	t.Cleanup(func() { _ = connection.Close() })

	input, err := anypb.New(&aiv1.TextGenerateInput{Prompt: "Say hello through Ollama"})
	if err != nil {
		t.Fatalf("pack text.generate input: %v", err)
	}
	request := &aiv1.ExecuteRequest{
		RequestId:  "sdk-module-ollama-e2e-001",
		Capability: "text.generate",
		Input:      input,
	}
	response, err := aiv1.NewAIServiceClient(connection).Execute(ctx, request)
	if err != nil {
		t.Fatalf("public SDK Execute failed: %v", err)
	}
	if response == nil {
		t.Fatal("public SDK returned a nil response")
	}
	if response.GetRequestId() != request.GetRequestId() || response.GetCapability() != request.GetCapability() {
		t.Fatalf("unexpected response identity: request_id=%q capability=%q", response.GetRequestId(), response.GetCapability())
	}
	var output aiv1.TextGenerateOutput
	if err := response.GetOutput().UnmarshalTo(&output); err != nil {
		t.Fatalf("unpack text.generate output: %v", err)
	}
	if output.GetText() != "E2E response from Ollama" {
		t.Fatalf("generated text = %q", output.GetText())
	}

	select {
	case actual := <-requests:
		if actual.Model != "qwen3:1.7b" || actual.Prompt != "Say hello through Ollama" || actual.Stream {
			t.Fatalf("unexpected Ollama HTTP request: %+v", actual)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Ollama HTTP endpoint did not receive the generation request")
	}

	if response.GetMetadata() == nil {
		t.Fatal("public SDK returned empty metadata")
	}
	metadata := response.GetMetadata().AsMap()
	if metadata["provider"] != "ollama" || metadata["model"] != "qwen3:1.7b" {
		t.Fatalf("unexpected provider metadata: %v", metadata)
	}
}
