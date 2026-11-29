//go:build !linux && !darwin && !windows

package runtimeprocess

import "os/exec"

// Platforms without a reviewed process-tree ownership implementation fail closed.
func configureProcess(*exec.Cmd) error {
	return ErrUnsupportedPlatform
}

func attachProcessBoundary(*exec.Cmd) (processBoundary, error) {
	return nil, ErrUnsupportedPlatform
}
