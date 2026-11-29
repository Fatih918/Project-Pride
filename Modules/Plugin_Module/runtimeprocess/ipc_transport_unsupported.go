//go:build !linux && !darwin && !windows

package runtimeprocess

import "pride-plugin-module/runtimeipc"

func ListenWorkerIPC(string) (IPCListener, error) {
	return nil, runtimeipc.ErrUnsupportedTransport
}
