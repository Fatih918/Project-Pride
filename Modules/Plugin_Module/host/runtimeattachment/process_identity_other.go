//go:build !linux && !darwin && !windows

package runtimeattachment

import (
	"context"
	"errors"
)

type unsupportedProcessIdentity struct{}

func NewProcessIdentityPort() ProcessIdentityPort {
	return unsupportedProcessIdentity{}
}

func (unsupportedProcessIdentity) Capture(context.Context, ProcessHandle, string) (ProcessLocator, error) {
	return ProcessLocator{}, errors.New("process-generation identity verification is not implemented for this platform")
}

func (unsupportedProcessIdentity) Verify(context.Context, ProcessLocator) (ProcessPresence, error) {
	return ProcessUnknown, errors.New("process-generation identity verification is not implemented for this platform")
}
