//go:build !windows

package runtimeipc

import (
	"context"
	"errors"
	"os"
)

var ErrWindowsPeerAuthentication = errors.New("runtime IPC Windows peer authentication failed")

type WindowsPeerConn struct {
	File    *os.File
	PeerPID uint32
}

type WindowsPeerListener struct{}

func ListenWindowsPeer(string) (*WindowsPeerListener, error) {
	return nil, ErrUnsupportedTransport
}

func (*WindowsPeerListener) Accept(context.Context, uint32) (*WindowsPeerConn, error) {
	return nil, ErrUnsupportedTransport
}

func (*WindowsPeerListener) Close() error {
	return nil
}

func DialWindowsPeer(context.Context, string, uint32) (*WindowsPeerConn, error) {
	return nil, ErrUnsupportedTransport
}
