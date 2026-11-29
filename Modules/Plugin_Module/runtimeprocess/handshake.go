package runtimeprocess

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"pride-plugin-module/lifecycle"
	"pride-plugin-module/runtimeipc"
)

const (
	DefaultHandshakeTimeout = 15 * time.Second
	HandshakeCleanupTimeout = 5 * time.Second
)

var (
	ErrHandshakeRejected = errors.New("Plugin worker authenticated handshake rejected")
	ErrHandshakeTimeout  = errors.New("Plugin worker authenticated handshake timed out")
)

type IPCConn interface {
	io.ReadWriteCloser
	SetDeadline(time.Time) error
}

type IPCListener interface {
	Accept(context.Context, int) (IPCConn, error)
	Close() error
}

func (s *Supervisor) Authenticate(ctx context.Context, operationID string, identity lifecycle.RuntimeIdentity, listener IPCListener) error {
	if s == nil || ctx == nil || identity.Validate() != nil || listener == nil {
		return ErrInvalidLaunchRequest
	}
	defer listener.Close()

	s.mu.Lock()
	record, exists := s.processes[identity]
	s.mu.Unlock()
	if !exists || record.operationID != operationID {
		return ErrProcessNotRunning
	}
	process := record.process
	if process == nil {
		return ErrProcessNotRunning
	}

	process.handshakeMu.Lock()
	defer process.handshakeMu.Unlock()

	select {
	case <-process.Done():
		return ErrProcessNotRunning
	default:
	}
	process.mu.RLock()
	alreadyReady := process.ready
	process.mu.RUnlock()
	if alreadyReady {
		return nil
	}

	if operationID == "" {
		return ErrInvalidLaunchRequest
	}
	handshakeCtx, cancel := context.WithTimeout(ctx, DefaultHandshakeTimeout)
	defer cancel()
	watchStopped := make(chan struct{})
	defer close(watchStopped)
	go func() {
		select {
		case <-process.Done():
			cancel()
		case <-watchStopped:
		}
	}()

	connection, err := listener.Accept(handshakeCtx, process.PID())
	if err != nil {
		return s.rejectHandshake(process, nil, err)
	}
	if connection == nil {
		return s.rejectHandshake(process, nil, ErrHandshakeRejected)
	}
	deadline, hasDeadline := handshakeCtx.Deadline()
	if !hasDeadline {
		deadline = time.Now().Add(DefaultHandshakeTimeout)
	}
	if err := connection.SetDeadline(deadline); err != nil {
		return s.rejectHandshake(process, connection, err)
	}

	challenge, err := runtimeipc.NewChallenge()
	if err != nil {
		return s.rejectHandshake(process, connection, err)
	}
	identityMessage := runtimeipc.RuntimeIdentity{
		PluginID:       string(identity.Artifact.PluginID),
		PluginVersion:  identity.Artifact.PluginVersion,
		InstanceID:     identity.InstanceID,
		ArtifactSHA256: identity.Artifact.SHA256,
	}
	hello := runtimeipc.Message{
		ProtocolVersion: runtimeipc.ProtocolVersion,
		Type:            runtimeipc.MessageHello,
		RequestID:       operationID,
		Identity:        &identityMessage,
		Challenge:       challenge,
	}
	if err := runtimeipc.WriteMessage(connection, hello); err != nil {
		return s.rejectHandshake(process, connection, err)
	}
	ready, err := runtimeipc.ReadMessage(connection)
	if err != nil {
		return s.rejectHandshake(process, connection, err)
	}
	if err := runtimeipc.ValidateReady(hello, ready); err != nil {
		return s.rejectHandshake(process, connection, err)
	}
	select {
	case <-process.Done():
		return s.rejectHandshake(process, connection, ErrProcessNotRunning)
	default:
	}

	process.mu.Lock()
	if process.ready {
		process.mu.Unlock()
		_ = connection.Close()
		return nil
	}
	process.ipcConn = connection
	process.ready = true
	process.mu.Unlock()
	return nil
}

func (s *Supervisor) rejectHandshake(process *Process, connection IPCConn, cause error) error {
	if connection != nil {
		_ = connection.Close()
	}
	if process == nil {
		return fmt.Errorf("%w: %v", ErrHandshakeRejected, cause)
	}
	cleanupCtx, cancel := context.WithTimeout(context.Background(), HandshakeCleanupTimeout)
	defer cancel()
	if process.boundary == nil {
		return lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
	}
	if err := process.boundary.Terminate(); err != nil {
		select {
		case <-process.Done():
		default:
			return lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
		}
	}
	select {
	case <-process.Done():
		return fmt.Errorf("%w: %v", ErrHandshakeRejected, cause)
	case <-cleanupCtx.Done():
		return lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
	}
}
