package integration

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/anypb"

	"pride-ai-module/configuration"
	executioncontract "pride-ai-module/contracts/execution"
	"pride-ai-module/execution"
	"pride-ai-module/implementation"
	"pride-ai-module/implementation/gemini"
	aiv1 "pride-ai-module/proto"
	"pride-ai-module/provider"
	"pride-ai-module/selection"
	"pride-ai-module/server"
	grpcsecurity "pride-ai-module/transport/grpc"
)

const (
	sdkBuildTimeout    = 90 * time.Second
	sdkReadyTimeout    = 20 * time.Second
	integrationTimeout = 120 * time.Second
)

func TestSDKServerToAIModuleGeminiAdapterE2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()

	fakeProvider := &sdkE2EFakeProvider{}
	var factoryCalls atomic.Int32

	configurationStore := configuration.NewMemoryStore()
	config := configuration.AIConfiguration{
		Ref:               "config-sdk-module-e2e",
		Name:              "SDK Module E2E",
		Type:              "gemini",
		ImplementationRef: "gemini",
		ConnectionParameters: map[string]any{
			"model": "test-model",
		},
	}
	if err := configurationStore.Create(ctx, config); err != nil {
		t.Fatalf("create AI configuration: %v", err)
	}
	if err := configurationStore.Select(ctx, config.Ref); err != nil {
		t.Fatalf("select AI configuration: %v", err)
	}

	selector := selection.NewService(
		selection.NewConfigurationStoreAdapter(configurationStore),
	)
	resolver := implementation.NewResolver()
	geminiAdapter, err := gemini.NewAdapterWithFactory(
		func(
			_ context.Context,
			executionContext executioncontract.AIExecutionContext,
		) (provider.Provider, error) {
			factoryCalls.Add(1)
			if executionContext.Configuration.ImplementationRef != "gemini" {
				return nil, fmt.Errorf("unexpected implementation: %q", executionContext.Configuration.ImplementationRef)
			}
			if executionContext.Configuration.ConnectionParameters["model"] != "test-model" {
				return nil, fmt.Errorf("unexpected model configuration")
			}
			if len(executionContext.Credential) != 0 {
				return nil, fmt.Errorf("test configuration unexpectedly resolved a credential")
			}
			return fakeProvider, nil
		},
	)
	if err != nil {
		t.Fatalf("create Gemini adapter: %v", err)
	}
	t.Cleanup(func() {
		if err := geminiAdapter.Close(); err != nil {
			t.Errorf("close Gemini adapter: %v", err)
		}
	})
	if err := resolver.Register("gemini", geminiAdapter); err != nil {
		t.Fatalf("register Gemini adapter: %v", err)
	}

	moduleExecutor := execution.NewExecutor(
		configurationStore,
		selector,
		resolver,
		nil,
	)
	caFile, serverCertFile, serverKeyFile, clientCertFile, clientKeyFile, sdkServerCertFile, sdkServerKeyFile, hostCertFile, hostKeyFile := createTestMTLSMaterial(t)
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", "mtls")
	t.Setenv("PRIDE_AI_MODULE_TLS_CERT_FILE", serverCertFile)
	t.Setenv("PRIDE_AI_MODULE_TLS_KEY_FILE", serverKeyFile)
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

	build := exec.CommandContext(
		buildCtx,
		"go",
		"build",
		"-o",
		sdkBinary,
		"./server/cmd/ai-sdk-server",
	)
	build.Dir = sdkDirectory
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build AI SDK server: %v\n%s", err, output)
	}

	sdkAddress := reserveTCPAddress(t)
	sdkCommand := exec.CommandContext(ctx, sdkBinary)
	sdkCommand.Dir = sdkDirectory
	sdkCommand.Env = setEnvironment(sdkProcessEnvironment(), map[string]string{
		"PRIDE_AI_MODULE_ADDR":                    moduleServer.Address(),
		"PRIDE_AI_SDK_ADDR":                       sdkAddress,
		"PRIDE_AI_TRANSPORT_MODE":                 "mtls",
		"PRIDE_AI_MODULE_TLS_CA_FILE":             caFile,
		"PRIDE_AI_MODULE_TLS_CLIENT_CERT_FILE":    clientCertFile,
		"PRIDE_AI_MODULE_TLS_CLIENT_KEY_FILE":     clientKeyFile,
		"PRIDE_AI_SDK_TLS_CERT_FILE":              sdkServerCertFile,
		"PRIDE_AI_SDK_TLS_KEY_FILE":               sdkServerKeyFile,
		"PRIDE_AI_SDK_TLS_CLIENT_CA_FILE":         caFile,
		"PRIDE_AI_SDK_ALLOWED_CLIENT_SPIFFE_ID":   "spiffe://pride.test/service/pride-host",
	})

	stdout, err := sdkCommand.StdoutPipe()
	if err != nil {
		t.Fatalf("create AI SDK stdout pipe: %v", err)
	}
	stderr, err := sdkCommand.StderrPipe()
	if err != nil {
		t.Fatalf("create AI SDK stderr pipe: %v", err)
	}
	logProcessOutput(t, "AI-SDK", stdout)
	logProcessOutput(t, "AI-SDK STDERR", stderr)

	if err := sdkCommand.Start(); err != nil {
		t.Fatalf("start AI SDK server: %v", err)
	}
	t.Cleanup(func() {
		stopProcess(sdkCommand)
	})

	roots := x509.NewCertPool()
	caPEM, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatalf("read E2E CA: %v", err)
	}
	if !roots.AppendCertsFromPEM(caPEM) {
		t.Fatal("E2E CA bundle contains no valid certificates")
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

	connection, err := grpc.NewClient(
		sdkAddress,
		grpc.WithTransportCredentials(clientCredentials),
	)
	if err != nil {
		t.Fatalf("connect to public AI SDK server: %v", err)
	}
	t.Cleanup(func() {
		_ = connection.Close()
	})

	client := aiv1.NewAIServiceClient(connection)
	input, err := anypb.New(&aiv1.TextGenerateInput{Prompt: "Say hello"})
	if err != nil {
		t.Fatalf("pack text.generate input: %v", err)
	}

	request := &aiv1.ExecuteRequest{
		RequestId:  "sdk-module-gemini-e2e-001",
		Capability: "text.generate",
		Input:      input,
	}
	response, err := client.Execute(ctx, request)
	if err != nil {
		t.Fatalf("public SDK Execute failed: %v", err)
	}
	if response == nil {
		t.Fatal("public SDK returned a nil response")
	}
	if response.GetRequestId() != request.GetRequestId() {
		t.Fatalf("request ID = %q, want %q", response.GetRequestId(), request.GetRequestId())
	}
	if response.GetCapability() != request.GetCapability() {
		t.Fatalf("capability = %q, want %q", response.GetCapability(), request.GetCapability())
	}
	if response.GetOutput() == nil {
		t.Fatal("public SDK returned an empty output")
	}

	var output aiv1.TextGenerateOutput
	if err := response.GetOutput().UnmarshalTo(&output); err != nil {
		t.Fatalf("unpack text.generate output: %v", err)
	}
	if output.GetText() != "E2E response from fake Gemini provider" {
		t.Fatalf("generated text = %q, unexpected response", output.GetText())
	}

	if calls := fakeProvider.calls.Load(); calls != 1 {
		t.Fatalf("provider calls = %d, want 1", calls)
	}
	if factoryCalls.Load() != 1 {
		t.Fatalf("provider factory calls = %d, want 1", factoryCalls.Load())
	}
	if promptValue := fakeProvider.prompt.Load(); promptValue != "Say hello" {
		t.Fatalf("provider prompt = %v, want %q", promptValue, "Say hello")
	}

	if response.GetMetadata() == nil {
		t.Fatal("public SDK returned empty metadata")
	}
	metadata := response.GetMetadata().AsMap()
	if metadata["provider"] != "fake-gemini" {
		t.Fatalf("provider metadata = %v, want fake-gemini", metadata["provider"])
	}

	// Verify cancellation crosses the public SDK Server, downstream Module
	// client, Module executor, adapter, and provider boundary.
	fakeProvider.started = make(chan struct{})
	fakeProvider.observedCancellation = make(chan struct{})
	cancelCtx, cancelRequest := context.WithCancel(ctx)
	cancelResult := make(chan error, 1)
	go func() {
		_, executeErr := client.Execute(cancelCtx, &aiv1.ExecuteRequest{
			RequestId:  "sdk-module-cancel-e2e",
			Capability: request.GetCapability(),
			Input:      request.GetInput(),
		})
		cancelResult <- executeErr
	}()

	select {
	case <-fakeProvider.started:
	case <-time.After(3 * time.Second):
		cancelRequest()
		t.Fatal("provider did not start cancellation acceptance request")
	}
	cancelRequest()

	select {
	case <-fakeProvider.observedCancellation:
	case <-time.After(3 * time.Second):
		t.Fatal("provider did not observe caller cancellation")
	}
	select {
	case executeErr := <-cancelResult:
		if status.Code(executeErr) != codes.Canceled {
			t.Fatalf("canceled Execute() status = %v, want %v (err: %v)", status.Code(executeErr), codes.Canceled, executeErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled SDK Execute() did not return")
	}

	// A caller deadline must also reach the provider, not merely expire at
	// the public SDK transport boundary.
	fakeProvider.started = make(chan struct{})
	fakeProvider.observedCancellation = make(chan struct{})
	deadlineCtx, cancelDeadline := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancelDeadline()
	deadlineResult := make(chan error, 1)
	go func() {
		_, executeErr := client.Execute(deadlineCtx, &aiv1.ExecuteRequest{
			RequestId:  "sdk-module-deadline-e2e",
			Capability: request.GetCapability(),
			Input:      request.GetInput(),
		})
		deadlineResult <- executeErr
	}()

	select {
	case <-fakeProvider.started:
	case <-time.After(3 * time.Second):
		t.Fatal("provider did not start deadline acceptance request")
	}
	select {
	case <-fakeProvider.observedCancellation:
	case <-time.After(3 * time.Second):
		t.Fatal("provider did not observe caller deadline")
	}
	select {
	case executeErr := <-deadlineResult:
		if status.Code(executeErr) != codes.DeadlineExceeded {
			t.Fatalf("deadline Execute() status = %v, want %v (err: %v)", status.Code(executeErr), codes.DeadlineExceeded, executeErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("deadline SDK Execute() did not return")
	}
}

type sdkE2EFakeProvider struct {
	calls                 atomic.Int32
	prompt                atomic.Value
	started               chan struct{}
	observedCancellation  chan struct{}
}

func (p *sdkE2EFakeProvider) Execute(
	ctx context.Context,
	request provider.Request,
) (provider.Response, error) {
	if err := ctx.Err(); err != nil {
		return provider.Response{}, err
	}
	if request.Capability != "text.generate" {
		return provider.Response{}, fmt.Errorf("unexpected capability: %q", request.Capability)
	}

	input, ok := request.Input.(*anypb.Any)
	if !ok || input == nil {
		return provider.Response{}, fmt.Errorf("expected protobuf Any input, got %T", request.Input)
	}
	var textInput aiv1.TextGenerateInput
	if err := input.UnmarshalTo(&textInput); err != nil {
		return provider.Response{}, fmt.Errorf("decode text.generate input: %w", err)
	}

	p.prompt.Store(textInput.GetPrompt())
	p.calls.Add(1)
	if p.started != nil {
		close(p.started)
		<-ctx.Done()
		close(p.observedCancellation)
		return provider.Response{}, ctx.Err()
	}
	return provider.Response{
		Output: &aiv1.TextGenerateOutput{
			Text: "E2E response from fake Gemini provider",
		},
		Metadata: map[string]any{
			"provider": "fake-gemini",
			"model":    "test-model",
		},
	}, nil
}

func createTestMTLSMaterial(t *testing.T) (string, string, string, string, string, string, string, string, string) {
	t.Helper()
	directory := t.TempDir()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate test CA key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(100),
		Subject:               pkix.Name{CommonName: "PRIDE AI E2E Test CA"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create test CA: %v", err)
	}
	caFile := filepath.Join(directory, "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600); err != nil {
		t.Fatalf("write test CA: %v", err)
	}

	writeLeaf := func(name string, serial int64, usage x509.ExtKeyUsage) (string, string) {
		t.Helper()
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("generate %s key: %v", name, err)
		}
		template := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: name},
			NotBefore:    time.Now().Add(-time.Minute),
			NotAfter:     time.Now().Add(time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{usage},
			DNSNames:     []string{"localhost"},
			IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		}
		if name == "ai-sdk-client" {
			identity, parseErr := url.Parse("spiffe://pride.test/service/ai-sdk-server")
			if parseErr != nil {
				t.Fatalf("parse SDK client SPIFFE identity: %v", parseErr)
			}
			template.URIs = []*url.URL{identity}
		}
		if name == "ai-host-client" {
			identity, parseErr := url.Parse("spiffe://pride.test/service/pride-host")
			if parseErr != nil {
				t.Fatalf("parse Host caller SPIFFE identity: %v", parseErr)
			}
			template.URIs = []*url.URL{identity}
		}
		certificateDER, err := x509.CreateCertificate(rand.Reader, template, caTemplate, &key.PublicKey, caKey)
		if err != nil {
			t.Fatalf("create %s certificate: %v", name, err)
		}
		keyDER, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			t.Fatalf("marshal %s key: %v", name, err)
		}
		certificateFile := filepath.Join(directory, name+".pem")
		keyFile := filepath.Join(directory, name+"-key.pem")
		if err := os.WriteFile(certificateFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificateDER}), 0o600); err != nil {
			t.Fatalf("write %s certificate: %v", name, err)
		}
		if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
			t.Fatalf("write %s key: %v", name, err)
		}
		return certificateFile, keyFile
	}

	serverCertFile, serverKeyFile := writeLeaf("ai-module-server", 101, x509.ExtKeyUsageServerAuth)
	clientCertFile, clientKeyFile := writeLeaf("ai-sdk-client", 102, x509.ExtKeyUsageClientAuth)
	sdkServerCertFile, sdkServerKeyFile := writeLeaf("ai-sdk-server", 103, x509.ExtKeyUsageServerAuth)
	hostCertFile, hostKeyFile := writeLeaf("ai-host-client", 104, x509.ExtKeyUsageClientAuth)
	return caFile, serverCertFile, serverKeyFile, clientCertFile, clientKeyFile, sdkServerCertFile, sdkServerKeyFile, hostCertFile, hostKeyFile
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	currentDirectory, err := os.Getwd()
	if err != nil {
		t.Fatalf("resolve integration test working directory: %v", err)
	}

	for directory := currentDirectory; ; directory = filepath.Dir(directory) {
		if _, err := os.Stat(filepath.Join(directory, "sdks", "ai", "go.mod")); err == nil {
			return directory
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			break
		}
	}
	t.Fatal("could not locate repository root containing sdks/ai/go.mod")
	return ""
}

func sdkServerBinaryName() string {
	if runtime.GOOS == "windows" {
		return "ai-sdk-server.exe"
	}
	return "ai-sdk-server"
}

func reserveTCPAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve SDK server address: %v", err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("release reserved SDK server address: %v", err)
	}
	return address
}

func waitForGRPCServer(
	t *testing.T,
	parent context.Context,
	address string,
	timeout time.Duration,
	transport credentials.TransportCredentials,
) {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	connection, err := grpc.NewClient(
		address,
		grpc.WithTransportCredentials(transport),
	)
	if err != nil {
		t.Fatalf("create readiness connection to %s: %v", address, err)
	}
	defer connection.Close()
	connection.Connect()

	for {
		state := connection.GetState()
		if state == connectivity.Ready {
			return
		}
		if state == connectivity.TransientFailure {
			connection.Connect()
		}
		if !connection.WaitForStateChange(ctx, state) {
			t.Fatalf("timed out waiting for gRPC server %s: %v", address, ctx.Err())
		}
	}
}

func sdkProcessEnvironment() []string {
	blocked := map[string]struct{}{
		"GEMINI_API_KEY":                    {},
		"PRIDE_AI_CREDENTIAL_ENCRYPTION_KEY": {},
		"PRIDE_AI_MODULE_DB":                 {},
		"PRIDE_AI_GEMINI_MODEL":              {},
		"PRIDE_AI_MODULE_TLS_CERT_FILE":       {},
		"PRIDE_AI_MODULE_TLS_KEY_FILE":        {},
		"PRIDE_AI_MODULE_TLS_CLIENT_CA_FILE":  {},
		"PRIDE_AI_MODULE_ALLOWED_CLIENT_SPIFFE_ID": {},
		"PRIDE_AI_SDK_TLS_CERT_FILE": {},
		"PRIDE_AI_SDK_TLS_KEY_FILE": {},
		"PRIDE_AI_SDK_TLS_CLIENT_CA_FILE": {},
		"PRIDE_AI_SDK_ALLOWED_CLIENT_SPIFFE_ID": {},
	}
	environment := make([]string, 0, len(os.Environ()))
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if _, sensitive := blocked[key]; sensitive {
			continue
		}
		environment = append(environment, entry)
	}
	return environment
}

func setEnvironment(environment []string, values map[string]string) []string {
	result := make([]string, 0, len(environment)+len(values))
	for _, entry := range environment {
		key, _, _ := strings.Cut(entry, "=")
		if _, replaced := values[key]; !replaced {
			result = append(result, entry)
		}
	}
	for key, value := range values {
		result = append(result, key+"="+value)
	}
	return result
}

func logProcessOutput(t *testing.T, name string, reader io.Reader) {
	t.Helper()
	go func() {
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			t.Logf("[%s] %s", name, scanner.Text())
		}
		if err := scanner.Err(); err != nil {
			t.Logf("[%s] output scanner: %v", name, err)
		}
	}()
}

func stopProcess(command *exec.Cmd) {
	if command == nil || command.Process == nil {
		return
	}
	_ = command.Process.Signal(os.Interrupt)

	done := make(chan struct{})
	go func() {
		_ = command.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = command.Process.Kill()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	}
}
