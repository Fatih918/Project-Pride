package ollama

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"google.golang.org/protobuf/types/known/anypb"

	"pride-ai-module/contracts/execution"
	prideerrors "pride-ai-module/errors"
	"pride-ai-module/implementation/local"
	aiv1 "pride-ai-module/proto"
	"pride-ai-module/provider"
)

const (
	CapabilityTextGenerate   = "text.generate"
	ConnectionParameterModel = "model"
	ConnectionParameterURL   = "endpoint"
	DefaultEndpoint          = "http://127.0.0.1:11434"
	maxResponseBytes         = 4 << 20
)

type RealProvider struct {
	client   *http.Client
	endpoint string
	model    string
}

type generateRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
	Stream bool   `json:"stream"`
}

type generateResponse struct {
	Response string `json:"response"`
	Error    string `json:"error"`
}

func NewRealProvider(
	ctx context.Context,
	executionContext execution.AIExecutionContext,
) (*RealProvider, error) {
	if ctx == nil {
		return nil, fmt.Errorf("Ollama provider context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(executionContext.Credential) != 0 {
		return nil, fmt.Errorf("Ollama local runtime does not accept credentials")
	}
	model, err := resolveStringParameter(executionContext.Configuration.ConnectionParameters, ConnectionParameterModel, "")
	if err != nil {
		return nil, err
	}
	endpoint, err := resolveStringParameter(executionContext.Configuration.ConnectionParameters, ConnectionParameterURL, DefaultEndpoint)
	if err != nil {
		return nil, err
	}
	endpoint, err = validateEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	return &RealProvider{
		client:   ollamaHTTPClient,
		endpoint: strings.TrimRight(endpoint, "/") + "/api/generate",
		model:    model,
	}, nil
}

var ollamaHTTPClient = &http.Client{
	Transport: &http.Transport{Proxy: nil},
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func (p *RealProvider) Execute(ctx context.Context, request provider.Request) (provider.Response, error) {
	if p == nil {
		return provider.Response{}, fmt.Errorf("Ollama provider must not be nil")
	}
	if ctx == nil {
		return provider.Response{}, fmt.Errorf("Ollama provider context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return provider.Response{}, err
	}
	if p.client == nil {
		return provider.Response{}, fmt.Errorf("Ollama HTTP client must not be nil")
	}
	if request.Capability != CapabilityTextGenerate {
		return provider.Response{}, prideerrors.New(
			prideerrors.CodeCapabilityUnsupported,
			fmt.Sprintf("Ollama capability %q is not supported", request.Capability),
		)
	}

	input, err := decodeTextGenerateInput(request.Input)
	if err != nil {
		return provider.Response{}, err
	}
	payload, err := json.Marshal(generateRequest{
		Model: p.model, Prompt: input.Prompt, Stream: false,
	})
	if err != nil {
		return provider.Response{}, fmt.Errorf("encode Ollama request: %w", err)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(payload))
	if err != nil {
		return provider.Response{}, fmt.Errorf("create Ollama request: %w", err)
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("Accept", "application/json")

	httpResponse, err := p.client.Do(httpRequest)
	if err != nil {
		return provider.Response{}, fmt.Errorf("Ollama request failed: %w", err)
	}
	defer httpResponse.Body.Close()

	body, err := io.ReadAll(io.LimitReader(httpResponse.Body, maxResponseBytes+1))
	if err != nil {
		return provider.Response{}, fmt.Errorf("read Ollama response: %w", err)
	}
	if len(body) > maxResponseBytes {
		return provider.Response{}, fmt.Errorf("Ollama response exceeds %d bytes", maxResponseBytes)
	}
	if httpResponse.StatusCode < http.StatusOK || httpResponse.StatusCode >= http.StatusMultipleChoices {
		return provider.Response{}, normalizeHTTPError(httpResponse.StatusCode, body)
	}

	var decoded generateResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return provider.Response{}, fmt.Errorf("decode Ollama response: %w", err)
	}
	if decoded.Error != "" {
		return provider.Response{}, fmt.Errorf("Ollama generation failed: %s", decoded.Error)
	}
	if strings.TrimSpace(decoded.Response) == "" {
		return provider.Response{}, fmt.Errorf("Ollama returned empty generated text")
	}

	return provider.Response{
		Output: &aiv1.TextGenerateOutput{Text: decoded.Response},
		Metadata: map[string]any{
			"provider": "ollama",
			"model":    p.model,
		},
	}, nil
}

func decodeTextGenerateInput(input any) (*aiv1.TextGenerateInput, error) {
	value, ok := input.(*anypb.Any)
	if !ok || value == nil {
		return nil, prideerrors.New(
			prideerrors.CodeInvalidRequest,
			"Ollama text.generate input must be a non-nil protobuf Any",
		)
	}
	result := &aiv1.TextGenerateInput{}
	if err := value.UnmarshalTo(result); err != nil {
		return nil, prideerrors.New(
			prideerrors.CodeInvalidRequest,
			"Ollama text.generate input has an invalid protobuf type",
		).WithCause(err)
	}
	if strings.TrimSpace(result.Prompt) == "" {
		return nil, prideerrors.New(
			prideerrors.CodeInvalidRequest,
			"Ollama text.generate prompt must not be empty",
		)
	}
	return result, nil
}

func resolveStringParameter(parameters map[string]any, key, fallback string) (string, error) {
	if parameters == nil {
		if fallback != "" {
			return fallback, nil
		}
		return "", fmt.Errorf("Ollama connection parameters must not be nil")
	}
	value, ok := parameters[key]
	if !ok {
		if fallback != "" {
			return fallback, nil
		}
		return "", fmt.Errorf("Ollama connection parameter %q is required", key)
	}
	result, ok := value.(string)
	if !ok || strings.TrimSpace(result) == "" {
		return "", fmt.Errorf("Ollama connection parameter %q must be a non-empty string", key)
	}
	return strings.TrimSpace(result), nil
}

func validateEndpoint(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("parse Ollama endpoint: %w", err)
	}
	if parsed.Scheme != "http" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("Ollama endpoint must be an http URL without credentials, query, or fragment")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", fmt.Errorf("Ollama endpoint must not include a path")
	}
	host := parsed.Hostname()
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", fmt.Errorf("Ollama endpoint must resolve to a loopback IP or localhost")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func NewRealProviderFactory() local.ProviderFactory {
	return func(ctx context.Context, executionContext execution.AIExecutionContext) (provider.Provider, error) {
		return NewRealProvider(ctx, executionContext)
	}
}

var _ provider.Provider = (*RealProvider)(nil)


func normalizeHTTPError(status int, body []byte) error {
	var errorResponse generateResponse
	_ = json.Unmarshal(body, &errorResponse)
	cause := fmt.Errorf("Ollama API returned HTTP %d: %s", status, errorResponse.Error)

	switch status {
	case http.StatusUnauthorized:
		return prideerrors.New(prideerrors.CodeAuthenticationError, "Ollama authentication failed").WithCause(cause)
	case http.StatusForbidden:
		return prideerrors.New(prideerrors.CodePermissionError, "Ollama permission denied").WithCause(cause)
	case http.StatusTooManyRequests:
		return prideerrors.New(prideerrors.CodeRateLimit, "Ollama rate limit exceeded").WithCause(cause)
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return prideerrors.New(prideerrors.CodeTimeoutError, "Ollama request timed out").WithCause(cause)
	case http.StatusNotFound:
		return prideerrors.New(prideerrors.CodeConfigurationError, "Ollama model or API endpoint was not found").WithCause(cause)
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return prideerrors.New(prideerrors.CodeInvalidRequest, "Ollama rejected the generation request").WithCause(cause)
	default:
		if status >= http.StatusInternalServerError {
			return prideerrors.New(prideerrors.CodeConnectionError, "Ollama service is temporarily unavailable").WithCause(cause)
		}
		return prideerrors.New(prideerrors.CodeRuntimeError, "Ollama request failed").WithCause(cause)
	}
}
