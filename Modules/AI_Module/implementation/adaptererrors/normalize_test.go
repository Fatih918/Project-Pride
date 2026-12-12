package adaptererrors_test

import (
	"context"
	"errors"
	"testing"

	prideerrors "pride-ai-module/errors"
	"pride-ai-module/implementation/adaptererrors"
)

func TestExecutionPreservesStandardizedErrorAndSetsRequestID(t *testing.T) {
	cause := errors.New("provider rejected request")
	original := prideerrors.New(prideerrors.CodeRateLimit, "rate limited").WithCause(cause)

	got := adaptererrors.Execution(original, "test", "request-1")
	var standardized *prideerrors.Error
	if !errors.As(got, &standardized) {
		t.Fatalf("expected standardized error, got %T", got)
	}
	if standardized.Code != prideerrors.CodeRateLimit {
		t.Fatalf("code = %q, want %q", standardized.Code, prideerrors.CodeRateLimit)
	}
	if standardized.RequestID != "request-1" {
		t.Fatalf("request ID = %q, want request-1", standardized.RequestID)
	}
	if !errors.Is(got, cause) {
		t.Fatal("expected underlying cause to remain discoverable")
	}
}

func TestExecutionNormalizesRawAndContextErrors(t *testing.T) {
	tests := []struct {
		name string
		err error
		want prideerrors.Code
	}{
		{name: "raw provider error", err: errors.New("internal failure"), want: prideerrors.CodeRuntimeError},
		{name: "canceled", err: context.Canceled, want: prideerrors.CodeTimeoutError},
		{name: "deadline", err: context.DeadlineExceeded, want: prideerrors.CodeTimeoutError},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := adaptererrors.Execution(test.err, "test", "request-2")
			var standardized *prideerrors.Error
			if !errors.As(got, &standardized) {
				t.Fatalf("expected standardized error, got %T", got)
			}
			if standardized.Code != test.want {
				t.Fatalf("code = %q, want %q", standardized.Code, test.want)
			}
			if standardized.RequestID != "request-2" {
				t.Fatalf("request ID = %q, want request-2", standardized.RequestID)
			}
			if !errors.Is(got, test.err) {
				t.Fatal("expected original cause to remain discoverable")
			}
		})
	}
}

func TestResolutionPreservesStandardizedError(t *testing.T) {
	original := prideerrors.New(prideerrors.CodeAuthenticationError, "credential unavailable")
	got := adaptererrors.Resolution(original, "test", "request-3")

	var standardized *prideerrors.Error
	if !errors.As(got, &standardized) {
		t.Fatalf("expected standardized error, got %T", got)
	}
	if standardized.Code != prideerrors.CodeAuthenticationError {
		t.Fatalf("code = %q, want %q", standardized.Code, prideerrors.CodeAuthenticationError)
	}
	if standardized.RequestID != "request-3" {
		t.Fatalf("request ID = %q, want request-3", standardized.RequestID)
	}
}

func TestResolutionNormalizesRawError(t *testing.T) {
	cause := errors.New("invalid endpoint")
	got := adaptererrors.Resolution(cause, "test", "request-4")

	var standardized *prideerrors.Error
	if !errors.As(got, &standardized) {
		t.Fatalf("expected standardized error, got %T", got)
	}
	if standardized.Code != prideerrors.CodeConfigurationError {
		t.Fatalf("code = %q, want %q", standardized.Code, prideerrors.CodeConfigurationError)
	}
	if standardized.RequestID != "request-4" {
		t.Fatalf("request ID = %q, want request-4", standardized.RequestID)
	}
	if !errors.Is(got, cause) {
		t.Fatal("expected original cause to remain discoverable")
	}
}

func TestNilErrorsRemainNil(t *testing.T) {
	if got := adaptererrors.Execution(nil, "test", "request"); got != nil {
		t.Fatalf("Execution(nil) = %v, want nil", got)
	}
	if got := adaptererrors.Resolution(nil, "test", "request"); got != nil {
		t.Fatalf("Resolution(nil) = %v, want nil", got)
	}
}

func TestResolutionClassifiesCancellationAsTimeout(t *testing.T) {
	got := adaptererrors.Resolution(context.Canceled, "test", "request-5")
	var standardized *prideerrors.Error
	if !errors.As(got, &standardized) {
		t.Fatalf("expected standardized error, got %T", got)
	}
	if standardized.Code != prideerrors.CodeTimeoutError {
		t.Fatalf("code = %q, want %q", standardized.Code, prideerrors.CodeTimeoutError)
	}
	if !errors.Is(got, context.Canceled) {
		t.Fatal("expected context cancellation cause to remain discoverable")
	}
}
