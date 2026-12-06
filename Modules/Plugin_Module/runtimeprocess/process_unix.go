//go:build linux || darwin

package runtimeprocess

import (
	"errors"
	"os/exec"
	"syscall"
)

func configureProcess(command *exec.Cmd) error {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

type unixProcessBoundary struct {
	pid int
}

func attachProcessBoundary(command *exec.Cmd) (ProcessBoundary, error) {
	if command == nil || command.Process == nil || command.Process.Pid <= 0 {
		return nil, ErrProcessNotRunning
	}
	return &unixProcessBoundary{pid: command.Process.Pid}, nil
}

func (b *unixProcessBoundary) Terminate() error {
	if b == nil || b.pid <= 0 {
		return ErrProcessNotRunning
	}
	err := syscall.Kill(-b.pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func (b *unixProcessBoundary) Close() error { return nil }
