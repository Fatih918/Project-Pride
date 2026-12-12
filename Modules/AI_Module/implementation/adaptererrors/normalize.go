package adaptererrors

import (
	"context"
	"errors"
	"fmt"

	prideerrors "pride-ai-module/errors"
)

// Execution converts provider execution failures into the stable PRIDE error
// contract. Existing PRIDE errors retain their code and metadata; raw provider
// and transport errors are classified without exposing their cause publicly.
func Execution(err error, providerName, requestID string) error {
	if err == nil {
		return nil
	}

	var standardized *prideerrors.Error
	if errors.As(err, &standardized) {
		return standardized.WithRequestID(requestID)
	}

	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return prideerrors.New(
			prideerrors.CodeTimeoutError,
			fmt.Sprintf("%s provider execution was canceled or timed out", providerName),
		).WithRequestID(requestID).WithCause(err)
	}

	return prideerrors.New(
		prideerrors.CodeRuntimeError,
		fmt.Sprintf("%s provider execution failed", providerName),
	).WithRequestID(requestID).WithCause(err)
}

// Resolution converts provider construction/configuration failures into the
// stable PRIDE error contract while preserving already-classified PRIDE errors.
func Resolution(err error, providerName, requestID string) error {
	if err == nil {
		return nil
	}

	var standardized *prideerrors.Error
	if errors.As(err, &standardized) {
		return standardized.WithRequestID(requestID)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return prideerrors.New(
			prideerrors.CodeTimeoutError,
			fmt.Sprintf("%s provider resolution was canceled or timed out", providerName),
		).WithRequestID(requestID).WithCause(err)
	}

	return prideerrors.New(
		prideerrors.CodeConfigurationError,
		fmt.Sprintf("%s provider resolution failed", providerName),
	).WithRequestID(requestID).WithCause(err)
}
