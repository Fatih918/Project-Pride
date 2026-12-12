package gemini

import (
	"context"
	"errors"

	prideerrors "pride-ai-module/errors"

	"google.golang.org/genai"
)

func normalizeProviderError(err error) error {
	if err == nil {
		return nil
	}

	// Preserve cancellation semantics before wrapping the error in a PRIDE
	// envelope. The shared adapter must be able to distinguish cancellation
	// and deadlines from ordinary provider runtime failures.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return prideerrors.New(
			prideerrors.CodeTimeoutError,
			"Gemini provider execution was canceled or timed out",
		).WithCause(err)
	}

	var apiErr genai.APIError

	if errors.As(err, &apiErr) {
		switch {
		case apiErr.Code == 401:
			return prideerrors.New(
				prideerrors.CodeAuthenticationError,
				"Gemini provider authentication failed",
			).WithCause(err)
		case apiErr.Code == 403:
			return prideerrors.New(
				prideerrors.CodePermissionError,
				"Gemini provider permission denied",
			).WithCause(err)
		case apiErr.Code == 429:
			return prideerrors.New(
				prideerrors.CodeRateLimit,
				"Gemini provider rate limit exceeded",
			).WithCause(err)
		case apiErr.Code == 408 || apiErr.Code == 504:
			return prideerrors.New(
				prideerrors.CodeTimeoutError,
				"Gemini provider request timed out",
			).WithCause(err)
		case apiErr.Code >= 500 && apiErr.Code <= 599:
			return prideerrors.New(
				prideerrors.CodeConnectionError,
				"Gemini provider service is temporarily unavailable",
			).WithCause(err)
		case apiErr.Code == 400 && isInvalidAPIKeyError(apiErr):
			return prideerrors.New(
				prideerrors.CodeAuthenticationError,
				"Gemini provider authentication failed",
			).WithCause(err)
		}
	}

	return prideerrors.New(
		prideerrors.CodeRuntimeError,
		"Gemini provider execution failed",
	).WithCause(err)
}

func isInvalidAPIKeyError(err genai.APIError) bool {
	if err.Status == "UNAUTHENTICATED" ||
		err.Status == "INVALID_API_KEY" {
		return true
	}

	for _, detail := range err.Details {
		if reason, ok := detail["reason"].(string); ok {
			switch reason {
			case "API_KEY_INVALID", "INVALID_API_KEY":
				return true
			}
		}

		if reason, ok := detail["Reason"].(string); ok {
			switch reason {
			case "API_KEY_INVALID", "INVALID_API_KEY":
				return true
			}
		}
	}

	return false
}
