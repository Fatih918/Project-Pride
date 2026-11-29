package runtimeprocess

import (
	"context"
	"errors"
	"fmt"
	"time"

	"pride-plugin-module/lifecycle"
	"pride-plugin-module/runtimeipc"
)

const DefaultShutdownTimeout = 5 * time.Second

var (
	ErrShutdownRejected          = errors.New("Plugin worker shutdown acknowledgement rejected")
	ErrShutdownOperationConflict = errors.New("Plugin worker shutdown operation conflicts with an earlier request")
)

// GracefulShutdown sends a bounded shutdown request over the authenticated
// worker channel, validates the matching acknowledgement, and waits until the
// owned process has actually exited. It never treats an acknowledgement alone
// as proof that the process stopped.
func (s *Supervisor) GracefulShutdown(ctx context.Context, request lifecycle.RuntimeStopRequest) error {
	if s == nil || ctx == nil || request.Validate() != nil {
		return ErrInvalidLaunchRequest
	}

	s.mu.Lock()
	record, exists := s.processes[request.Identity]
	s.mu.Unlock()
	if !exists || record.process == nil {
		return lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
	}
	process := record.process

	process.handshakeMu.Lock()
	defer process.handshakeMu.Unlock()

	select {
	case <-process.Done():
		process.closeIPCConnection()
		return nil
	default:
	}

	identity := runtimeipc.RuntimeIdentity{
		PluginID:       string(request.Identity.Artifact.PluginID),
		PluginVersion:  request.Identity.Artifact.PluginVersion,
		InstanceID:     request.Identity.InstanceID,
		ArtifactSHA256: request.Identity.Artifact.SHA256,
	}
	message := runtimeipc.Message{
		ProtocolVersion: runtimeipc.ProtocolVersion,
		Type:            runtimeipc.MessageShutdown,
		RequestID:       request.OperationID,
		Identity:        &identity,
	}
	if err := message.Validate(); err != nil {
		return ErrInvalidLaunchRequest
	}

	process.mu.RLock()
	connection := process.ipcConn
	ready := process.ready
	acknowledged := process.shutdownAcked
	previousRequestID := process.shutdownRequestID
	process.mu.RUnlock()

	if !ready || connection == nil {
		return lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
	}

	shutdownCtx, cancel := context.WithTimeout(ctx, DefaultShutdownTimeout)
	defer cancel()
	if acknowledged {
		if previousRequestID != request.OperationID {
			return errors.Join(ErrShutdownOperationConflict,
				lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown})
		}
		return waitForWorkerExit(shutdownCtx, process)
	}

	deadline, ok := shutdownCtx.Deadline()
	if !ok {
		deadline = time.Now().Add(DefaultShutdownTimeout)
	}
	if err := connection.SetDeadline(deadline); err != nil {
		return lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
	}

	if err := runtimeipc.WriteMessage(connection, message); err != nil {
		select {
		case <-process.Done():
			process.closeIPCConnection()
			return nil
		default:
			if shutdownCtx.Err() != nil || isTimeoutError(err) {
				return lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureStopTimedOut, Retryable: true}
			}
			return lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
		}
	}

	acknowledgement, err := runtimeipc.ReadMessage(connection)
	if err != nil {
		select {
		case <-process.Done():
			process.closeIPCConnection()
			return nil
		default:
			if shutdownCtx.Err() != nil || isTimeoutError(err) {
				return lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureStopTimedOut, Retryable: true}
			}
			return lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
		}
	}
	if err := validateShutdownAcknowledgement(message, acknowledgement); err != nil {
		return errors.Join(fmt.Errorf("%w: %v", ErrShutdownRejected, err),
			lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown})
	}

	process.mu.Lock()
	if process.shutdownAcked && process.shutdownRequestID != request.OperationID {
		process.mu.Unlock()
		return errors.Join(ErrShutdownOperationConflict,
			lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown})
	}
	process.shutdownAcked = true
	process.shutdownRequestID = request.OperationID
	process.mu.Unlock()

	return waitForWorkerExit(shutdownCtx, process)
}

func validateShutdownAcknowledgement(request, acknowledgement runtimeipc.Message) error {
	if err := request.Validate(); err != nil || request.Type != runtimeipc.MessageShutdown {
		return runtimeipc.ErrInvalidMessage
	}
	if err := acknowledgement.Validate(); err != nil || acknowledgement.Type != runtimeipc.MessageShutdownAck {
		return runtimeipc.ErrInvalidMessage
	}
	if request.ProtocolVersion != acknowledgement.ProtocolVersion ||
		request.RequestID != acknowledgement.RequestID ||
		request.Identity == nil || acknowledgement.Identity == nil ||
		*request.Identity != *acknowledgement.Identity {
		return runtimeipc.ErrHandshakeMismatch
	}
	return nil
}

func waitForWorkerExit(ctx context.Context, process *Process) error {
	select {
	case <-process.Done():
		process.closeIPCConnection()
		return nil
	default:
	}
	select {
	case <-process.Done():
		process.closeIPCConnection()
		return nil
	case <-ctx.Done():
		select {
		case <-process.Done():
			process.closeIPCConnection()
			return nil
		default:
			return lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureStopTimedOut, Retryable: true}
		}
	}
}

func (p *Process) closeIPCConnection() {
	if p == nil {
		return
	}
	p.mu.Lock()
	connection := p.ipcConn
	p.ipcConn = nil
	p.ready = false
	p.mu.Unlock()
	if connection != nil {
		_ = connection.Close()
	}
}

func isTimeoutError(err error) bool {
	var timeout interface{ Timeout() bool }
	return errors.As(err, &timeout) && timeout.Timeout()
}
