//go:build windows

package runtimeprocess

import (
	"context"
	"fmt"

	"pride-plugin-module/runtimeipc"
)

type windowsIPCListener struct {
	listener *runtimeipc.WindowsPeerListener
}

func ListenWorkerIPC(endpoint string) (IPCListener, error) {
	listener, err := runtimeipc.ListenWindowsPeer(endpoint)
	if err != nil {
		return nil, err
	}
	return &windowsIPCListener{listener: listener}, nil
}

func (l *windowsIPCListener) Accept(ctx context.Context, expectedPID int) (IPCConn, error) {
	if l == nil || l.listener == nil || expectedPID <= 0 {
		return nil, ErrInvalidLaunchRequest
	}
	connection, err := l.listener.Accept(ctx, uint32(expectedPID))
	if err != nil {
		return nil, err
	}
	if connection == nil || connection.File == nil {
		return nil, fmt.Errorf("%w: empty authenticated named-pipe connection", ErrHandshakeRejected)
	}
	return connection.File, nil
}

func (l *windowsIPCListener) Close() error {
	if l == nil || l.listener == nil {
		return nil
	}
	return l.listener.Close()
}
