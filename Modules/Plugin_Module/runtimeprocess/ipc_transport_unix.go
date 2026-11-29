//go:build linux || darwin

package runtimeprocess

import (
	"context"
	"fmt"

	"pride-plugin-module/runtimeipc"
)

type unixIPCListener struct {
	listener *runtimeipc.UnixPeerListener
}

func ListenWorkerIPC(endpoint string) (IPCListener, error) {
	listener, err := runtimeipc.ListenUnixPeer(endpoint)
	if err != nil {
		return nil, err
	}
	return &unixIPCListener{listener: listener}, nil
}

func (l *unixIPCListener) Accept(ctx context.Context, expectedPID int) (IPCConn, error) {
	if l == nil || l.listener == nil {
		return nil, ErrInvalidLaunchRequest
	}
	connection, err := l.listener.Accept(ctx, expectedPID)
	if err != nil {
		return nil, err
	}
	if connection == nil || connection.Conn == nil {
		return nil, fmt.Errorf("%w: empty authenticated Unix connection", ErrHandshakeRejected)
	}
	return connection.Conn, nil
}

func (l *unixIPCListener) Close() error {
	if l == nil || l.listener == nil {
		return nil
	}
	return l.listener.Close()
}
