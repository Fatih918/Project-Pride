package runtimeprocess

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"pride-plugin-module/lifecycle"
	"pride-plugin-module/runtimeipc"
)

const (
	MaxCapturedOutputBytes = 64 * 1024
	MaxSupervisedProcesses = 256
	IPCEndpointEnvironment = "PRIDE_RUNTIME_IPC_ENDPOINT"
	ProtocolEnvironment    = "PRIDE_RUNTIME_PROTOCOL_VERSION"
)

var (
	ErrInvalidLaunchRequest = errors.New("invalid Plugin worker launch request")
	ErrUnsupportedPlatform  = errors.New("Plugin worker process supervision is unsupported on this platform")
	ErrRuntimeAlreadyOwned  = errors.New("runtime identity is already owned by another process")
	ErrOperationConflict    = errors.New("worker launch operation conflicts with an existing operation")
	ErrSupervisorCapacity   = errors.New("worker supervisor capacity reached")
	ErrProcessNotRunning    = errors.New("Plugin worker process is not running")
	ErrProcessStillRunning  = errors.New("Plugin worker process is still running")
)

type LaunchRequest struct {
	OperationID      string
	Identity         lifecycle.RuntimeIdentity
	ExecutablePath   string
	ExecutableSHA256 string
	WorkingDirectory string
	IPCEndpoint      string
}

func (r LaunchRequest) Validate() error {
	if strings.TrimSpace(r.OperationID) == "" || len(r.OperationID) > 128 ||
		r.Identity.Validate() != nil ||
		!filepath.IsAbs(r.ExecutablePath) || filepath.Clean(r.ExecutablePath) != r.ExecutablePath ||
		len(r.ExecutableSHA256) != 64 || strings.ToLower(r.ExecutableSHA256) != r.ExecutableSHA256 ||
		!filepath.IsAbs(r.WorkingDirectory) || filepath.Clean(r.WorkingDirectory) != r.WorkingDirectory ||
		r.IPCEndpoint == "" || len(r.IPCEndpoint) > 240 ||
		strings.ContainsAny(r.IPCEndpoint, "\x00\r\n") {
		return ErrInvalidLaunchRequest
	}
	return nil
}

type OutputSnapshot struct {
	Data      []byte
	Truncated uint64
}

type ringBuffer struct {
	mu        sync.Mutex
	data      []byte
	start     int
	size      int
	truncated uint64
}

func newRingBuffer(capacity int) *ringBuffer {
	return &ringBuffer{data: make([]byte, capacity)}
}

func (b *ringBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, value := range p {
		if b.size < len(b.data) {
			index := (b.start + b.size) % len(b.data)
			b.data[index] = value
			b.size++
		} else {
			b.data[b.start] = value
			b.start = (b.start + 1) % len(b.data)
			b.truncated++
		}
	}
	return len(p), nil
}

func (b *ringBuffer) Snapshot() OutputSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	result := make([]byte, b.size)
	for i := 0; i < b.size; i++ {
		result[i] = b.data[(b.start+i)%len(b.data)]
	}
	return OutputSnapshot{Data: result, Truncated: b.truncated}
}

type processBoundary interface {
	Terminate() error
	Close() error
}

type Process struct {
	identity          lifecycle.RuntimeIdentity
	command           *exec.Cmd
	boundary          processBoundary
	stdout            *ringBuffer
	stderr            *ringBuffer
	done              chan struct{}
	waitErr           error
	mu                sync.RWMutex
	handshakeMu       sync.Mutex
	ipcConn           IPCConn
	ready             bool
	shutdownRequestID string
	shutdownAcked     bool
}

func (p *Process) Identity() lifecycle.RuntimeIdentity { return p.identity }
func (p *Process) PID() int {
	if p == nil || p.command == nil || p.command.Process == nil {
		return 0
	}
	return p.command.Process.Pid
}
func (p *Process) Done() <-chan struct{} { return p.done }
func (p *Process) WaitError() (error, bool) {
	select {
	case <-p.done:
		p.mu.RLock()
		defer p.mu.RUnlock()
		return p.waitErr, true
	default:
		return nil, false
	}
}
func (p *Process) Stdout() OutputSnapshot { return p.stdout.Snapshot() }
func (p *Process) Stderr() OutputSnapshot { return p.stderr.Snapshot() }

type processRecord struct {
	operationID string
	process     *Process
}

type Supervisor struct {
	mu         sync.Mutex
	processes  map[lifecycle.RuntimeIdentity]processRecord
	operations map[string]lifecycle.RuntimeIdentity
}

func NewSupervisor() *Supervisor {
	return &Supervisor{
		processes:  make(map[lifecycle.RuntimeIdentity]processRecord),
		operations: make(map[string]lifecycle.RuntimeIdentity),
	}
}

// Launch starts exactly one native executable without a shell, inherited
// environment, caller-controlled arguments, or inherited stdin. It does not
// claim the worker is Ready; the authenticated IPC handshake is a later step.
func (s *Supervisor) Launch(ctx context.Context, request LaunchRequest) (*Process, error) {
	if s == nil || ctx == nil || request.Validate() != nil {
		return nil, ErrInvalidLaunchRequest
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateLaunchFiles(request); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if existingIdentity, ok := s.operations[request.OperationID]; ok {
		if existingIdentity != request.Identity {
			return nil, ErrOperationConflict
		}
		if record, exists := s.processes[request.Identity]; exists && record.operationID == request.OperationID {
			return record.process, nil
		}
		return nil, ErrOperationConflict
	}
	if _, exists := s.processes[request.Identity]; exists {
		return nil, ErrRuntimeAlreadyOwned
	}
	if len(s.processes) >= MaxSupervisedProcesses {
		return nil, ErrSupervisorCapacity
	}

	command := exec.Command(request.ExecutablePath)
	command.Dir = request.WorkingDirectory
	command.Env = []string{
		IPCEndpointEnvironment + "=" + request.IPCEndpoint,
		ProtocolEnvironment + "=" + runtimeipc.ProtocolVersion,
	}
	command.Stdin = nil
	stdout := newRingBuffer(MaxCapturedOutputBytes)
	stderr := newRingBuffer(MaxCapturedOutputBytes)
	command.Stdout = stdout
	command.Stderr = stderr
	if err := configureProcess(command); err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start Plugin worker process: %w", err)
	}
	boundary, err := attachProcessBoundary(command)
	if err != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		return nil, fmt.Errorf("attach Plugin worker process boundary: %w", err)
	}
	process := &Process{
		identity: request.Identity,
		command:  command,
		boundary: boundary,
		stdout:   stdout,
		stderr:   stderr,
		done:     make(chan struct{}),
	}
	s.processes[request.Identity] = processRecord{operationID: request.OperationID, process: process}
	s.operations[request.OperationID] = request.Identity
	go func() {
		err := command.Wait()
		_ = boundary.Close()
		process.mu.Lock()
		process.waitErr = err
		process.mu.Unlock()
		close(process.done)
	}()
	return process, nil
}

// Terminate kills the owned process boundary and waits for confirmed reaping.
// It never targets an arbitrary PID supplied by the caller.
func (s *Supervisor) Terminate(ctx context.Context, identity lifecycle.RuntimeIdentity) error {
	if s == nil || ctx == nil || identity.Validate() != nil {
		return ErrInvalidLaunchRequest
	}
	s.mu.Lock()
	record, ok := s.processes[identity]
	s.mu.Unlock()
	if !ok {
		return ErrProcessStillRunning
	}
	return terminateProcess(ctx, record.process)
}

// TerminateOwned terminates only the exact process object and launch operation
// currently registered with this supervisor. Binding cleanup to the process
// pointer prevents a delayed caller from terminating a newer process that
// happens to reuse the same runtime identity.
func (s *Supervisor) TerminateOwned(
	ctx context.Context,
	process *Process,
	identity lifecycle.RuntimeIdentity,
	operationID string,
) error {
	if s == nil || ctx == nil || process == nil || identity.Validate() != nil || operationID == "" {
		return ErrInvalidLaunchRequest
	}
	s.mu.Lock()
	record, ok := s.processes[identity]
	owned := ok && record.process == process && record.operationID == operationID &&
		process.identity == identity
	s.mu.Unlock()
	if !owned {
		return ErrProcessStillRunning
	}
	return terminateProcess(ctx, process)
}

func terminateProcess(ctx context.Context, process *Process) error {
	if process == nil || ctx == nil {
		return ErrInvalidLaunchRequest
	}
	process.handshakeMu.Lock()
	defer process.handshakeMu.Unlock()
	select {
	case <-process.Done():
		process.closeIPCConnection()
		return nil
	default:
	}
	process.closeIPCConnection()
	if process.boundary == nil {
		return lifecycle.RuntimeFailure{Code: lifecycle.RuntimeFailureOutcomeUnknown}
	}
	if err := process.boundary.Terminate(); err != nil {
		select {
		case <-process.Done():
			return nil
		default:
			return fmt.Errorf("terminate Plugin worker process boundary: %w", err)
		}
	}
	select {
	case <-process.Done():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Forget releases a confirmed-exited process record. A live or ambiguous
// process remains owned by the supervisor and continues consuming capacity.
func (s *Supervisor) Forget(identity lifecycle.RuntimeIdentity) error {
	if s == nil || identity.Validate() != nil {
		return ErrInvalidLaunchRequest
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.processes[identity]
	if !ok {
		return nil
	}
	select {
	case <-record.process.Done():
		delete(s.processes, identity)
		delete(s.operations, record.operationID)
		return nil
	default:
		return ErrProcessNotRunning
	}
}

func validateLaunchFiles(request LaunchRequest) error {
	executable, err := os.Lstat(request.ExecutablePath)
	if err != nil || !executable.Mode().IsRegular() || executable.Mode()&os.ModeSymlink != 0 {
		return ErrInvalidLaunchRequest
	}
	working, err := os.Lstat(request.WorkingDirectory)
	if err != nil || !working.IsDir() || working.Mode()&os.ModeSymlink != 0 {
		return ErrInvalidLaunchRequest
	}
	if executable.Size() <= 0 || executable.Size() > 128*1024*1024 {
		return ErrInvalidLaunchRequest
	}
	if executable.Mode().Perm()&0o111 == 0 && runtime.GOOS != "windows" {
		return ErrInvalidLaunchRequest
	}
	file, err := os.Open(request.ExecutablePath)
	if err != nil {
		return ErrInvalidLaunchRequest
	}
	defer file.Close()
	hasher := sha256.New()
	if _, err := io.CopyN(hasher, file, executable.Size()); err != nil && err != io.EOF {
		return ErrInvalidLaunchRequest
	}
	if hex.EncodeToString(hasher.Sum(nil)) != request.ExecutableSHA256 {
		return ErrInvalidLaunchRequest
	}
	return nil
}
