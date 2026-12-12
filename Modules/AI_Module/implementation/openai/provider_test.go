package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/anypb"

	"pride-ai-module/configuration"
	"pride-ai-module/contracts/execution"
	prideerrors "pride-ai-module/errors"
	aiv1 "pride-ai-module/proto"
	"pride-ai-module/provider"
)

func testExecutionContext() execution.AIExecutionContext {
	return execution.AIExecutionContext{
		Configuration: configuration.AIConfiguration{
			Ref: "openai-test",
			ConnectionParameters: map[string]any{
				ConnectionParameterModel: "gpt-test-model",
			},
		},
		Credential: []byte("sk-test-secret"),
	}
}

func TestNewRealProviderAndExecuteTextGenerate(t *testing.T) {
	var gotAuthorization, gotContentType string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthorization = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
			t.Errorf("request = %s %s, want POST /v1/responses", r.Method, r.URL.Path)
		}
		var request responseRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if request.Model != "gpt-test-model" || request.Input != "Write a test response" {
			t.Errorf("request payload = %#v", request)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"OpenAI response"}]}]}`))
	}))
	defer server.Close()

	provider, err := newRealProvider(context.Background(), testExecutionContext(), server.URL, server.Client())
	if err != nil {
		t.Fatalf("newRealProvider: %v", err)
	}
	defer provider.Close()

	input, err := anypb.New(&aiv1.TextGenerateInput{Prompt: "Write a test response"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := provider.Execute(context.Background(), providerRequest("text.generate", input))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	output, ok := result.Output.(*aiv1.TextGenerateOutput)
	if !ok || output.GetText() != "OpenAI response" {
		t.Fatalf("output = %#v", result.Output)
	}
	if result.Metadata["provider"] != "openai" || result.Metadata["model"] != "gpt-test-model" {
		t.Fatalf("metadata = %#v", result.Metadata)
	}
	if gotAuthorization != "Bearer sk-test-secret" || gotContentType != "application/json" {
		t.Fatalf("headers authorization=%q content-type=%q", gotAuthorization, gotContentType)
	}
}

func providerRequest(capability string, input any) provider.Request {
	return provider.Request{Capability: capability, Input: input}
}

func TestNewRealProviderValidatesConfigurationAndCredential(t *testing.T) {
	tests := []struct {
		name string
		config execution.AIExecutionContext
		wantCode prideerrors.Code
	}{
		{name: "missing credential", config: execution.AIExecutionContext{Configuration: testExecutionContext().Configuration}, wantCode: prideerrors.CodeAuthenticationError},
		{name: "missing model", config: execution.AIExecutionContext{Credential: []byte("sk-test")}, wantCode: prideerrors.CodeConfigurationError},
		{name: "wrong model type", config: execution.AIExecutionContext{Credential: []byte("sk-test"), Configuration: configuration.AIConfiguration{ConnectionParameters: map[string]any{ConnectionParameterModel: 42}}}, wantCode: prideerrors.CodeConfigurationError},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := newRealProvider(context.Background(), test.config, "http://127.0.0.1:1", http.DefaultClient)
			var prideError *prideerrors.Error
			if !errors.As(err, &prideError) || prideError.Code != test.wantCode {
				t.Fatalf("error = %v, want PRIDE code %s", err, test.wantCode)
			}
		})
	}
}

func TestRealProviderRejectsUnsupportedAndInvalidInput(t *testing.T) {
	provider, err := newRealProvider(context.Background(), testExecutionContext(), "http://127.0.0.1:1", http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	defer provider.Close()

	if _, err := provider.Execute(context.Background(), providerRequest("image.generate", nil)); err == nil {
		t.Fatal("expected unsupported capability error")
	}
	input, err := anypb.New(&aiv1.TextGenerateInput{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Execute(context.Background(), providerRequest(CapabilityTextGenerate, input)); err == nil {
		t.Fatal("expected empty prompt error")
	}
}

func TestRealProviderNormalizesHTTPStatus(t *testing.T) {
	tests := []struct {
		status int
		code prideerrors.Code
	}{
		{http.StatusUnauthorized, prideerrors.CodeAuthenticationError},
		{http.StatusForbidden, prideerrors.CodePermissionError},
		{http.StatusTooManyRequests, prideerrors.CodeRateLimit},
		{http.StatusRequestTimeout, prideerrors.CodeTimeoutError},
		{http.StatusBadRequest, prideerrors.CodeInvalidRequest},
		{http.StatusNotFound, prideerrors.CodeConfigurationError},
		{http.StatusInternalServerError, prideerrors.CodeConnectionError},
	}
	for _, test := range tests {
		t.Run(fmt.Sprint(test.status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(`{"error":{"type":"test_error","code":"test_code","message":"do not expose this"}}`))
			}))
			defer server.Close()
			provider, err := newRealProvider(context.Background(), testExecutionContext(), server.URL, server.Client())
			if err != nil {
				t.Fatal(err)
			}
			defer provider.Close()
			input, _ := anypb.New(&aiv1.TextGenerateInput{Prompt: "hello"})
			_, err = provider.Execute(context.Background(), providerRequest(CapabilityTextGenerate, input))
			var prideError *prideerrors.Error
			if !errors.As(err, &prideError) || prideError.Code != test.code {
				t.Fatalf("error = %v, want code %s", err, test.code)
			}
			if strings.Contains(err.Error(), "do not expose this") || strings.Contains(err.Error(), "sk-test-secret") {
				t.Fatalf("error leaked sensitive response content: %v", err)
			}
		})
	}
}

func TestRealProviderRejectsMalformedAndEmptyResponses(t *testing.T) {
	for _, body := range []string{"not-json", `{"status":"completed","output":[]}`, `{"status":"failed","output":[]}`} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()
			provider, err := newRealProvider(context.Background(), testExecutionContext(), server.URL, server.Client())
			if err != nil {
				t.Fatal(err)
			}
			defer provider.Close()
			input, _ := anypb.New(&aiv1.TextGenerateInput{Prompt: "hello"})
			if _, err := provider.Execute(context.Background(), providerRequest(CapabilityTextGenerate, input)); err == nil {
				t.Fatal("expected malformed/incomplete/empty response error")
			}
		})
	}
}

func TestRealProviderPropagatesCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	provider, err := newRealProvider(context.Background(), testExecutionContext(), server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer provider.Close()

	input, _ := anypb.New(&aiv1.TextGenerateInput{Prompt: "hello"})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := provider.Execute(ctx, providerRequest(CapabilityTextGenerate, input))
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not reach test server")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("provider did not return after cancellation")
	}
}

func TestRealProviderCloseClearsCredential(t *testing.T) {
	provider, err := newRealProvider(context.Background(), testExecutionContext(), "http://127.0.0.1:1", http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if err := provider.Close(); err != nil {
		t.Fatal(err)
	}
	if len(provider.apiKey) != 0 {
		t.Fatal("provider credential was not cleared")
	}
}

func TestValidateEndpointRequiresHTTPSExceptLoopback(t *testing.T) {
	valid := []string{"https://api.openai.com", "https://gateway.example.com/", "http://127.0.0.1:8080", "http://localhost:8080"}
	for _, endpoint := range valid {
		if _, err := validateEndpoint(endpoint); err != nil {
			t.Errorf("validateEndpoint(%q): %v", endpoint, err)
		}
	}
	invalid := []string{"http://api.openai.com", "ftp://api.openai.com", "https://user:pass@example.com", "https://api.openai.com/path", "https://api.openai.com?key=value"}
	for _, endpoint := range invalid {
		if _, err := validateEndpoint(endpoint); err == nil {
			t.Errorf("validateEndpoint(%q) unexpectedly succeeded", endpoint)
		}
	}
}

func TestRealProviderPropagatesInFlightDeadline(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)

	provider, err := newRealProvider(context.Background(), testExecutionContext(), server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer provider.Close()

	input, err := anypb.New(&aiv1.TextGenerateInput{Prompt: "deadline during generation"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	request := providerRequest(CapabilityTextGenerate, input)
	result := make(chan error, 1)
	go func() {
		_, err := provider.Execute(ctx, request)
		result <- err
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not reach OpenAI test server")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Execute error = %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("provider did not return after in-flight deadline")
	}
}
