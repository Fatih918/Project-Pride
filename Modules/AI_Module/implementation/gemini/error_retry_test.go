package gemini

import (
	"context"
	"errors"
	"strconv"
	"testing"

	prideerrors "pride-ai-module/errors"

	"google.golang.org/genai"
)

func TestNormalizeProviderErrorCancellationAndDeadline(t *testing.T) {
	tests := []struct {
		name string
		err error
	}{
		{name: "canceled", err: context.Canceled},
		{name: "deadline", err: context.DeadlineExceeded},
		{name: "wrapped cancellation", err: errors.Join(errors.New("provider transport"), context.Canceled)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := normalizeProviderError(test.err)
			var prideErr *prideerrors.Error
			if !errors.As(err, &prideErr) {
				t.Fatalf("error = %T, want PRIDE error", err)
			}
			if prideErr.Code != prideerrors.CodeTimeoutError {
				t.Fatalf("code = %q, want %q", prideErr.Code, prideerrors.CodeTimeoutError)
			}
			if !errors.Is(err, test.err) {
				t.Fatalf("normalized error does not preserve cause %v", test.err)
			}
		})
	}
}

func TestNormalizeProviderErrorHTTPStatusParity(t *testing.T) {
	tests := []struct {
		status int
		code prideerrors.Code
	}{
		{408, prideerrors.CodeTimeoutError},
		{429, prideerrors.CodeRateLimit},
		{500, prideerrors.CodeConnectionError},
		{502, prideerrors.CodeConnectionError},
		{503, prideerrors.CodeConnectionError},
		{504, prideerrors.CodeTimeoutError},
	}
	for _, test := range tests {
		t.Run(strconv.Itoa(test.status), func(t *testing.T) {
			original := genai.APIError{Code: test.status, Status: "TEST_STATUS", Message: "provider failure"}
			err := normalizeProviderError(original)
			var prideErr *prideerrors.Error
			if !errors.As(err, &prideErr) {
				t.Fatalf("error = %T, want PRIDE error", err)
			}
			if prideErr.Code != test.code {
				t.Fatalf("status %d code = %q, want %q", test.status, prideErr.Code, test.code)
			}
			if prideErr.Cause == nil {
				t.Fatal("expected original provider error as cause")
			}
		})
	}
}
