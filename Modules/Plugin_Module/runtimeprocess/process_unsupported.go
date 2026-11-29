//go:build !linux && !darwin

package runtimeprocess

import "os/exec"

// Platforms without a reviewed process-tree ownership implementation fail
// closed. Windows Job Object launch support is implemented in a later slice.
func configureProcess(*exec.Cmd) error {
	return ErrUnsupportedPlatform
}

func terminateProcess(*exec.Cmd) error {
	return ErrUnsupportedPlatform
}
