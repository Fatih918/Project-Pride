package ollama

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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

func textRequest(t *testing.T, prompt string) provider.Request {
	t.Helper()
	input, err := anypb.New(&aiv1.TextGenerateInput{Prompt: prompt})
	if err != nil {
		t.Fatal(err)
	}
	return provider.Request{Capability: CapabilityTextGenerate, Input: input}
}

func providerForServer(t *testing.T, server *httptest.Server, model string) *RealProvider {
	t.Helper()
	host, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return &RealProvider{
		client: server.Client(),
		endpoint: "http://" + net.JoinHostPort(host, port) + "/api/generate",
		model: model,
	}
}

func TestRealProviderExecuteTextGenerate(t *testing.T) {
	requests := make(chan generateRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body generateRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		requests <- body
		_, _ = w.Write([]byte(`{"response":"hello from Ollama","done":true}`))
	}))
	defer server.Close()

	p := providerForServer(t, server, "qwen3:1.7b")
	response, err := p.Execute(context.Background(), textRequest(t, "hello"))
	if err != nil {
		t.Fatal(err)
	}
	body := <-requests
	if body.Model != "qwen3:1.7b" || body.Prompt != "hello" || body.Stream {
		t.Fatalf("unexpected request: %+v", body)
	}
	output, ok := response.Output.(*aiv1.TextGenerateOutput)
	if !ok || output.Text != "hello from Ollama" {
		t.Fatalf("output = %#v", response.Output)
	}
	if response.Metadata["provider"] != "ollama" || response.Metadata["model"] != "qwen3:1.7b" {
		t.Fatalf("metadata = %#v", response.Metadata)
	}
}

func TestNewRealProviderUsesConfiguration(t *testing.T) {
	p, err := NewRealProvider(context.Background(), execution.AIExecutionContext{
		Configuration: configuration.AIConfiguration{
			ConnectionParameters: map[string]any{ConnectionParameterModel: "qwen3:1.7b"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.model != "qwen3:1.7b" || p.endpoint != DefaultEndpoint+"/api/generate" {
		t.Fatalf("provider = %+v", p)
	}
}

func TestNewRealProviderRejectsCredentials(t *testing.T) {
	_, err := NewRealProvider(context.Background(), execution.AIExecutionContext{
		Credential: []byte("unexpected-secret"),
		Configuration: configuration.AIConfiguration{
			ConnectionParameters: map[string]any{ConnectionParameterModel: "qwen3:1.7b"},
		},
	})
	if err == nil {
		t.Fatal("expected credentials to be rejected")
	}
}

func TestNewRealProviderRejectsNonLoopbackEndpoint(t *testing.T) {
	_, err := NewRealProvider(context.Background(), execution.AIExecutionContext{
		Configuration: configuration.AIConfiguration{
			ConnectionParameters: map[string]any{
				ConnectionParameterModel: "qwen3:1.7b",
				ConnectionParameterURL: "http://example.com:11434",
			},
		},
	})
	if err == nil {
		t.Fatal("expected non-loopback endpoint rejection")
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestRealProviderPropagatesCancellation(t *testing.T) {
	requestContext := make(chan context.Context, 1)
	client := &http.Client{
		Transport: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			requestContext <- request.Context()
			<-request.Context().Done()
			return nil, request.Context().Err()
		}),
	}
	p := &RealProvider{
		client: client,
		endpoint: "http://127.0.0.1:11434/api/generate",
		model: "qwen3:1.7b",
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := p.Execute(ctx, textRequest(t, "cancel me"))
		result <- err
	}()

	var outgoingContext context.Context
	select {
	case outgoingContext = <-requestContext:
	case <-time.After(5 * time.Second):
		t.Fatal("HTTP transport did not receive the outgoing request")
	}
	cancel()
	select {
	case <-outgoingContext.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("outgoing HTTP request context was not canceled")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("provider did not return after request cancellation")
	}
}

func TestRealProviderRejectsUnsupportedCapability(t *testing.T) {
	p := &RealProvider{client: http.DefaultClient, endpoint: "http://127.0.0.1:11434/api/generate", model: "qwen3:1.7b"}
	_, err := p.Execute(context.Background(), provider.Request{Capability: "embedding.generate"})
	if err == nil {
		t.Fatal("expected unsupported capability error")
	}
}

func TestRealProviderRejectsEmptyPrompt(t *testing.T) {
	p := &RealProvider{client: http.DefaultClient, endpoint: "http://127.0.0.1:11434/api/generate", model: "qwen3:1.7b"}
	_, err := p.Execute(context.Background(), textRequest(t, "  "))
	if err == nil {
		t.Fatal("expected empty prompt error")
	}
}

func TestRealProviderReportsOllamaModelNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"model 'missing-model' not found"}`))
	}))
	defer server.Close()
	p := providerForServer(t, server, "missing-model")
	_, err := p.Execute(context.Background(), textRequest(t, "hello"))
	var prideError *prideerrors.Error
	if !errors.As(err, &prideError) || prideError.Code != prideerrors.CodeConfigurationError {
		t.Fatalf("error = %v, want CONFIGURATION_ERROR", err)
	}
	if !strings.Contains(fmt.Sprint(errors.Unwrap(err)), "model 'missing-model' not found") {
		t.Fatalf("error cause = %v, want model-not-found detail", errors.Unwrap(err))
	}
}

func TestRealProviderNormalizesHTTPStatusAndDoesNotRetryRateLimits(t *testing.T) {
	tests := []struct {
		status int
		code   prideerrors.Code
	}{
		{http.StatusUnauthorized, prideerrors.CodeAuthenticationError},
		{http.StatusForbidden, prideerrors.CodePermissionError},
		{http.StatusTooManyRequests, prideerrors.CodeRateLimit},
		{http.StatusRequestTimeout, prideerrors.CodeTimeoutError},
		{http.StatusGatewayTimeout, prideerrors.CodeTimeoutError},
		{http.StatusBadRequest, prideerrors.CodeInvalidRequest},
		{http.StatusNotFound, prideerrors.CodeConfigurationError},
		{http.StatusInternalServerError, prideerrors.CodeConnectionError},
	}
	for _, test := range tests {
		t.Run(fmt.Sprint(test.status), func(t *testing.T) {
			requestCount := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requestCount++
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(`{"error":"test failure"}`))
			}))
			defer server.Close()
			p := providerForServer(t, server, "qwen3:1.7b")
			_, err := p.Execute(context.Background(), textRequest(t, "hello"))
			var prideError *prideerrors.Error
			if !errors.As(err, &prideError) || prideError.Code != test.code {
				t.Fatalf("error = %v, want code %s", err, test.code)
			}
			if requestCount != 1 {
				t.Fatalf("HTTP request count = %d, want exactly one (no automatic retry)", requestCount)
			}
		})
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

	p := providerForServer(t, server, "qwen3:1.7b")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	request := textRequest(t, "deadline during generation")
	result := make(chan error, 1)
	go func() {
		_, err := p.Execute(ctx, request)
		result <- err
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not reach Ollama test server")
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
