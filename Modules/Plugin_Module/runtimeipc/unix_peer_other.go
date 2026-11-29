//go:build !linux && !darwin

package runtimeipc

import (
	"context"
	"errors"
)

var (
	ErrPeerAuthentication   = errors.New("runtime IPC peer authentication failed")
	ErrUnsupportedTransport = errors.New("runtime IPC transport is unsupported on this platform")
)

type PeerCredentials struct {
	PID int
	UID uint32
	GID uint32
}

type UnixPeerConn struct {
	Peer PeerCredentials
}

type UnixPeerListener struct{}

func ListenUnixPeer(string) (*UnixPeerListener, error) {
	return nil, ErrUnsupportedTransport
}

func (*UnixPeerListener) Accept(context.Context, int) (*UnixPeerConn, error) {
	return nil, ErrUnsupportedTransport
}

func (*UnixPeerListener) Close() error {
	return nil
}

func DialUnixPeer(context.Context, string, int) (*UnixPeerConn, error) {
	return nil, ErrUnsupportedTransport
}
