package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"google.golang.org/protobuf/types/known/anypb"

	"pride-ai-module/contracts/execution"
	prideerrors "pride-ai-module/errors"
	aiv1 "pride-ai-module/proto"
	"pride-ai-module/provider"
)

const (
	CapabilityTextGenerate   = "text.generate"
	ConnectionParameterModel    = "model"
	ConnectionParameterEndpoint = "endpoint"
	DefaultEndpoint             = "https://api.openai.com"
	maxResponseBytes         = 4 << 20
)

type RealProvider struct {
	client   *http.Client
	endpoint string
	model    string
	apiKey   []byte
}

type responseRequest struct {
	Model string `json:"model"`
	Input string `json:"input"`
}

type responseEnvelope struct {
	Status string `json:"status"`
	Output []struct {
		Type    string `json:"type"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
	Error *struct {
		Code    string `json:"code"`
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func NewRealProvider(ctx context.Context, executionContext execution.AIExecutionContext) (*RealProvider, error) {
	endpoint, err := resolveEndpoint(executionContext.Configuration.ConnectionParameters)
	if err != nil {
		return nil, err
	}
	return newRealProvider(ctx, executionContext, endpoint, openAIHTTPClient)
}

func newRealProvider(
	ctx context.Context,
	executionContext execution.AIExecutionContext,
	endpoint string,
	client *http.Client,
) (*RealProvider, error) {
	if ctx == nil {
		return nil, fmt.Errorf("OpenAI provider context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if client == nil {
		return nil, fmt.Errorf("OpenAI HTTP client must not be nil")
	}
	endpoint, err := validateEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	if len(executionContext.Credential) == 0 || strings.TrimSpace(string(executionContext.Credential)) == "" {
		return nil, prideerrors.New(prideerrors.CodeAuthenticationError, "OpenAI API credential is required")
	}
	model, err := resolveModel(executionContext.Configuration.ConnectionParameters)
	if err != nil {
		return nil, err
	}
	return &RealProvider{
		client:   client,
		endpoint: strings.TrimRight(endpoint, "/") + "/v1/responses",
		model:    model,
		apiKey:   append([]byte(nil), executionContext.Credential...),
	}, nil
}

var openAIHTTPClient = &http.Client{
	Transport: http.DefaultTransport,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// Close clears the credential copy retained by this per-execution provider.
func (p *RealProvider) Close() error {
	if p == nil {
		return nil
	}
	clear(p.apiKey)
	p.apiKey = nil
	return nil
}

func (p *RealProvider) Execute(ctx context.Context, request provider.Request) (provider.Response, error) {
	if p == nil {
		return provider.Response{}, fmt.Errorf("OpenAI provider must not be nil")
	}
	if ctx == nil {
		return provider.Response{}, fmt.Errorf("OpenAI provider context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return provider.Response{}, err
	}
	if p.client == nil {
		return provider.Response{}, fmt.Errorf("OpenAI HTTP client must not be nil")
	}
	if len(p.apiKey) == 0 {
		return provider.Response{}, prideerrors.New(prideerrors.CodeAuthenticationError, "OpenAI API credential is unavailable")
	}
	if request.Capability != CapabilityTextGenerate {
		return provider.Response{}, prideerrors.New(prideerrors.CodeCapabilityUnsupported, "OpenAI does not support the requested capability")
	}

	input, err := decodeTextGenerateInput(request.Input)
	if err != nil {
		return provider.Response{}, prideerrors.New(prideerrors.CodeInvalidRequest, "OpenAI text.generate input is invalid").WithCause(err)
	}
	payload, err := json.Marshal(responseRequest{Model: p.model, Input: input.Prompt})
	if err != nil {
		return provider.Response{}, fmt.Errorf("encode OpenAI Responses API request: %w", err)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(payload))
	if err != nil {
		return provider.Response{}, fmt.Errorf("create OpenAI Responses API request: %w", err)
	}
	httpRequest.Header.Set("Authorization", "Bearer "+string(p.apiKey))
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("Accept", "application/json")

	httpResponse, err := p.client.Do(httpRequest)
	if err != nil {
		return provider.Response{}, normalizeTransportError(err)
	}
	defer httpResponse.Body.Close()

	body, err := io.ReadAll(io.LimitReader(httpResponse.Body, maxResponseBytes+1))
	if err != nil {
		return provider.Response{}, fmt.Errorf("read OpenAI Responses API response: %w", err)
	}
	if len(body) > maxResponseBytes {
		return provider.Response{}, prideerrors.New(prideerrors.CodeRuntimeError, "OpenAI response exceeded the configured response limit")
	}
	if httpResponse.StatusCode < http.StatusOK || httpResponse.StatusCode >= http.StatusMultipleChoices {
		return provider.Response{}, normalizeHTTPError(httpResponse.StatusCode, body)
	}

	var decoded responseEnvelope
	if err := json.Unmarshal(body, &decoded); err != nil {
		return provider.Response{}, prideerrors.New(prideerrors.CodeRuntimeError, "OpenAI returned a malformed response").WithCause(err)
	}
	if decoded.Error != nil {
		return provider.Response{}, prideerrors.New(prideerrors.CodeRuntimeError, "OpenAI response reported a generation error")
	}
	if decoded.Status != "" && decoded.Status != "completed" {
		return provider.Response{}, prideerrors.New(prideerrors.CodeRuntimeError, "OpenAI response did not complete successfully")
	}

	var generated strings.Builder
	for _, item := range decoded.Output {
		if item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "output_text" {
				generated.WriteString(part.Text)
			}
		}
	}
	text := strings.TrimSpace(generated.String())
	if text == "" {
		return provider.Response{}, prideerrors.New(prideerrors.CodeRuntimeError, "OpenAI returned empty generated text")
	}

	return provider.Response{
		Output: &aiv1.TextGenerateOutput{Text: text},
		Metadata: map[string]any{
			"provider": "openai",
			"model":    p.model,
		},
	}, nil
}

func decodeTextGenerateInput(input any) (*aiv1.TextGenerateInput, error) {
	value, ok := input.(*anypb.Any)
	if !ok || value == nil {
		return nil, fmt.Errorf("text.generate input must be a non-nil protobuf Any")
	}
	result := &aiv1.TextGenerateInput{}
	if err := value.UnmarshalTo(result); err != nil {
		return nil, fmt.Errorf("decode text.generate input: %w", err)
	}
	if strings.TrimSpace(result.Prompt) == "" {
		return nil, fmt.Errorf("text.generate prompt must not be empty")
	}
	return result, nil
}


func resolveEndpoint(parameters map[string]any) (string, error) {
	value, ok := parameters[ConnectionParameterEndpoint]
	if !ok {
		return DefaultEndpoint, nil
	}
	endpoint, ok := value.(string)
	if !ok || strings.TrimSpace(endpoint) == "" {
		return "", prideerrors.New(prideerrors.CodeConfigurationError, "OpenAI endpoint configuration must be a non-empty string")
	}
	return validateEndpoint(strings.TrimSpace(endpoint))
}

func validateEndpoint(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", prideerrors.New(prideerrors.CodeConfigurationError, "OpenAI endpoint is invalid").WithCause(err)
	}
	if parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return "", prideerrors.New(prideerrors.CodeConfigurationError, "OpenAI endpoint must be an origin URL without credentials, path, query, or fragment")
	}
	if parsed.Scheme == "https" {
		return strings.TrimRight(parsed.String(), "/"), nil
	}
	if parsed.Scheme == "http" {
		host := parsed.Hostname()
		ip := net.ParseIP(host)
		if host == "localhost" || (ip != nil && ip.IsLoopback()) {
			return strings.TrimRight(parsed.String(), "/"), nil
		}
	}
	return "", prideerrors.New(prideerrors.CodeConfigurationError, "OpenAI endpoint must use HTTPS; HTTP is permitted only for loopback test endpoints")
}

func resolveModel(parameters map[string]any) (string, error) {
	value, ok := parameters[ConnectionParameterModel]
	if !ok {
		return "", prideerrors.New(prideerrors.CodeConfigurationError, "OpenAI model configuration is required")
	}
	model, ok := value.(string)
	if !ok || strings.TrimSpace(model) == "" {
		return "", prideerrors.New(prideerrors.CodeConfigurationError, "OpenAI model configuration must be a non-empty string")
	}
	return strings.TrimSpace(model), nil
}

func normalizeHTTPError(status int, body []byte) error {
	var apiError struct {
		Error struct {
			Code string `json:"code"`
			Type string `json:"type"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &apiError)
	cause := fmt.Errorf("OpenAI API returned HTTP %d (type=%q code=%q)", status, apiError.Error.Type, apiError.Error.Code)
	switch status {
	case http.StatusUnauthorized:
		return prideerrors.New(prideerrors.CodeAuthenticationError, "OpenAI authentication failed").WithCause(cause)
	case http.StatusForbidden:
		return prideerrors.New(prideerrors.CodePermissionError, "OpenAI permission denied").WithCause(cause)
	case http.StatusTooManyRequests:
		return prideerrors.New(prideerrors.CodeRateLimit, "OpenAI rate limit exceeded").WithCause(cause)
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return prideerrors.New(prideerrors.CodeTimeoutError, "OpenAI request timed out").WithCause(cause)
	case http.StatusNotFound:
		return prideerrors.New(prideerrors.CodeConfigurationError, "OpenAI model or API endpoint was not found").WithCause(cause)
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return prideerrors.New(prideerrors.CodeInvalidRequest, "OpenAI rejected the generation request").WithCause(cause)
	default:
		if status >= http.StatusInternalServerError {
			return prideerrors.New(prideerrors.CodeConnectionError, "OpenAI service is temporarily unavailable").WithCause(cause)
		}
		return prideerrors.New(prideerrors.CodeRuntimeError, "OpenAI request failed").WithCause(cause)
	}
}

func normalizeTransportError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return prideerrors.New(prideerrors.CodeTimeoutError, "OpenAI request timed out").WithCause(err)
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return prideerrors.New(prideerrors.CodeTimeoutError, "OpenAI request timed out").WithCause(err)
	}
	return prideerrors.New(prideerrors.CodeConnectionError, "could not connect to OpenAI").WithCause(err)
}

func NewRealProviderFactory() ProviderFactory {
	return func(ctx context.Context, executionContext execution.AIExecutionContext) (provider.Provider, error) {
		return NewRealProvider(ctx, executionContext)
	}
}

var _ provider.Provider = (*RealProvider)(nil)
