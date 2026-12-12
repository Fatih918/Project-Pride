package integration

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/types/known/anypb"

	"pride-ai-module/configuration"
	"pride-ai-module/execution"
	"pride-ai-module/implementation"
	"pride-ai-module/implementation/local"
	"pride-ai-module/implementation/ollama"
	aiv1 "pride-ai-module/proto"
	"pride-ai-module/selection"
	"pride-ai-module/server"
	grpcsecurity "pride-ai-module/transport/grpc"
)

const (
	liveOllamaOptInEnv = "PRIDE_AI_RUN_LIVE_OLLAMA_E2E"
	liveOllamaModelEnv = "PRIDE_AI_LIVE_OLLAMA_MODEL"
	liveOllamaURLenv   = "PRIDE_AI_LIVE_OLLAMA_ENDPOINT"
	defaultLiveModel  = "qwen3:1.7b"
	defaultLiveURL    = "http://127.0.0.1:11434"
)

func TestSDKServerToAIModuleLiveOllamaE2E(t *testing.T) {
	if os.Getenv(liveOllamaOptInEnv) != "1" {
		t.Skipf("set %s=1 to run against a real local Ollama daemon", liveOllamaOptInEnv)
	}

	model := envOrDefault(liveOllamaModelEnv, defaultLiveModel)
	endpoint, err := validateLiveOllamaEndpoint(envOrDefault(liveOllamaURLenv, defaultLiveURL))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	requireOllamaModel(t, ctx, endpoint, model)

	configurationStore := configuration.NewMemoryStore()
	config := configuration.AIConfiguration{
		Ref:               "config-live-ollama-e2e",
		Name:              "Live Ollama E2E",
		Type:              "local",
		ImplementationRef: "ollama",
		ConnectionParameters: map[string]any{
			ollama.ConnectionParameterModel: model,
			ollama.ConnectionParameterURL:   endpoint,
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
	ollamaAdapter, err := local.NewAdapterWithFactory(ollama.NewRealProviderFactory())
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
		t.Fatalf("create AI SDK stdout pipe: %v", err)
	}
	stderr, err := sdkCommand.StderrPipe()
	if err != nil {
		t.Fatalf("create AI SDK stderr pipe: %v", err)
	}
	logProcessOutput(t, "AI-SDK-LIVE-OLLAMA", stdout)
	logProcessOutput(t, "AI-SDK-LIVE-OLLAMA STDERR", stderr)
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

	input, err := anypb.New(&aiv1.TextGenerateInput{
		Prompt: "Reply with a concise greeting and identify yourself as a local model.",
	})
	if err != nil {
		t.Fatalf("pack text.generate input: %v", err)
	}
	request := &aiv1.ExecuteRequest{
		RequestId:  "sdk-module-live-ollama-e2e-001",
		Capability: "text.generate",
		Input:      input,
	}
	response, err := aiv1.NewAIServiceClient(connection).Execute(ctx, request)
	if err != nil {
		t.Fatalf("public SDK Execute against live Ollama failed: %v", err)
	}
	if response == nil || response.GetOutput() == nil {
		t.Fatal("public SDK returned an empty response")
	}
	var output aiv1.TextGenerateOutput
	if err := response.GetOutput().UnmarshalTo(&output); err != nil {
		t.Fatalf("unpack text.generate output: %v", err)
	}
	if strings.TrimSpace(output.GetText()) == "" {
		t.Fatal("live Ollama returned empty generated text")
	}
	if response.GetMetadata() == nil {
		t.Fatal("public SDK returned empty provider metadata")
	}
	metadata := response.GetMetadata().AsMap()
	if metadata["provider"] != "ollama" || metadata["model"] != model {
		t.Fatalf("unexpected provider metadata: %v; want provider=ollama model=%s", metadata, model)
	}

	t.Logf("live Ollama acceptance passed: endpoint=%s model=%s generated_chars=%d", endpoint, model, len(output.GetText()))
}

func requireOllamaModel(t *testing.T, ctx context.Context, endpoint, model string) {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/api/tags", nil)
	if err != nil {
		t.Fatalf("create Ollama availability request: %v", err)
	}
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("connect to Ollama at %s: %v; start Ollama and verify its endpoint", endpoint, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("Ollama /api/tags returned HTTP %d", response.StatusCode)
	}

	var payload struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&payload); err != nil {
		t.Fatalf("decode Ollama model list: %v", err)
	}
	for _, available := range payload.Models {
		if available.Name == model {
			return
		}
	}
	t.Fatalf("Ollama model %q is not installed; run: ollama pull %s", model, model)
}

func envOrDefault(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}


func validateLiveOllamaEndpoint(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("parse live Ollama endpoint: %w", err)
	}
	if parsed.Scheme != "http" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("live Ollama endpoint must be an http URL without credentials, query, or fragment")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", fmt.Errorf("live Ollama endpoint must not include a path")
	}
	host := parsed.Hostname()
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", fmt.Errorf("live Ollama endpoint must use a loopback IP or localhost")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}
