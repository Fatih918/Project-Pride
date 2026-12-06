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
	"sort"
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

// ProcessBoundary is the supervisor-owned OS containment handle. The handle
// remains open after process exit until the Host completes fresh containment
// inspection and explicitly calls Forget.
type ProcessBoundary interface {
	Terminate() error
	Close() error
}

// ProcessLaunchBoundary configures placement before the executable can run and
// validates the started process against the prepared boundary. Implementations
// must fail closed; Configure must never silently weaken the requested boundary.
type ProcessLaunchBoundary interface {
	ProcessBoundary
	Configure(*exec.Cmd) error
	Attach(*exec.Cmd) error
}

type Process struct {
	identity          lifecycle.RuntimeIdentity
	command           *exec.Cmd
	boundary          ProcessBoundary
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
	return s.launch(ctx, request, nil)
}

// LaunchWithBoundary starts a worker using a Host-prepared containment
// boundary. The supervisor takes ownership of the boundary for the duration of
// this call; on failure it closes the boundary, and on success it retains the
// boundary until explicit Forget.
func (s *Supervisor) LaunchWithBoundary(ctx context.Context, request LaunchRequest, boundary ProcessLaunchBoundary) (*Process, error) {
	if boundary == nil {
		return nil, ErrInvalidLaunchRequest
	}
	return s.launch(ctx, request, boundary)
}

func (s *Supervisor) launch(ctx context.Context, request LaunchRequest, launchBoundary ProcessLaunchBoundary) (_ *Process, returnErr error) {
	boundaryTransferred := false
	if launchBoundary != nil {
		defer func() {
			if !boundaryTransferred {
				if closeErr := launchBoundary.Close(); closeErr != nil {
					returnErr = errors.Join(returnErr, fmt.Errorf("close unused Plugin worker launch boundary: %w", closeErr))
				}
			}
		}()
	}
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
	if launchBoundary != nil {
		if err := launchBoundary.Configure(command); err != nil {
			return nil, fmt.Errorf("configure Plugin worker launch boundary: %w", err)
		}
	} else if err := configureProcess(command); err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start Plugin worker process: %w", err)
	}
	var boundary ProcessBoundary
	if launchBoundary != nil {
		if err := launchBoundary.Attach(command); err != nil {
			terminateErr := launchBoundary.Terminate()
			killErr := command.Process.Kill()
			_ = command.Wait()
			if errors.Is(killErr, os.ErrProcessDone) {
				killErr = nil
			}
			return nil, errors.Join(
				fmt.Errorf("attach Plugin worker process to prepared boundary: %w", err),
				wrapBoundaryCleanupError("terminate failed-attachment cgroup", terminateErr),
				wrapBoundaryCleanupError("kill failed-attachment process", killErr),
			)
		}
		boundary = launchBoundary
	} else {
		var err error
		boundary, err = attachProcessBoundary(command)
		if err != nil {
			_ = command.Process.Kill()
			_ = command.Wait()
			return nil, fmt.Errorf("attach Plugin worker process boundary: %w", err)
		}
	}
	boundaryTransferred = true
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
		process.mu.Lock()
		process.waitErr = err
		process.mu.Unlock()
		close(process.done)
	}()
	return process, nil
}

// Terminate kills the owned process boundary and waits for confirmed reaping.
// It never targets an arbitrary PID supplied by the caller.
func wrapBoundaryCleanupError(operation string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, err)
}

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

// TerminateAll force-terminates every process currently owned by this
// supervisor. It deliberately retains confirmed-exited process records and
// their boundary resources: a Host cleanup coordinator must inspect fresh
// containment evidence before calling Forget. Callers should attempt
// lifecycle-level graceful Stop operations before using this as the final
// Host-shutdown fallback. Failed or ambiguous processes remain registered.
func (s *Supervisor) TerminateAll(ctx context.Context) error {
	if s == nil || ctx == nil {
		return ErrInvalidLaunchRequest
	}

	type ownedProcess struct {
		identity    lifecycle.RuntimeIdentity
		operationID string
		process     *Process
	}

	s.mu.Lock()
	owned := make([]ownedProcess, 0, len(s.processes))
	for identity, record := range s.processes {
		owned = append(owned, ownedProcess{
			identity:    identity,
			operationID: record.operationID,
			process:     record.process,
		})
	}
	s.mu.Unlock()

	sort.Slice(owned, func(i, j int) bool {
		left, right := owned[i].identity, owned[j].identity
		if left.InstanceID != right.InstanceID {
			return left.InstanceID < right.InstanceID
		}
		if left.Artifact.PluginID != right.Artifact.PluginID {
			return left.Artifact.PluginID < right.Artifact.PluginID
		}
		if left.Artifact.PluginVersion != right.Artifact.PluginVersion {
			return left.Artifact.PluginVersion < right.Artifact.PluginVersion
		}
		return left.Artifact.SHA256 < right.Artifact.SHA256
	})

	var failures []error
	for _, record := range owned {
		if record.process == nil {
			failures = append(failures, fmt.Errorf("runtime %s has no owned process: %w", record.identity.InstanceID, ErrProcessStillRunning))
			continue
		}

		select {
		case <-record.process.Done():
		default:
			if err := s.TerminateOwned(ctx, record.process, record.identity, record.operationID); err != nil {
				select {
				case <-record.process.Done():
					// Confirmed exit takes precedence over a simultaneous context
					// cancellation returned while waiting for process reaping.
				default:
					failures = append(failures, fmt.Errorf("terminate runtime %s: %w", record.identity.InstanceID, err))
					continue
				}
			}
		}

	}
	return errors.Join(failures...)
}

func (s *Supervisor) forgetOwned(identity lifecycle.RuntimeIdentity, process *Process, operationID string) error {
	if s == nil || process == nil || operationID == "" {
		return ErrInvalidLaunchRequest
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, exists := s.processes[identity]
	if !exists {
		return nil
	}
	if record.process != process || record.operationID != operationID {
		return ErrProcessStillRunning
	}
	select {
	case <-process.Done():
		if process.boundary != nil {
			if err := process.boundary.Close(); err != nil {
				return fmt.Errorf("close released Plugin worker boundary: %w", err)
			}
		}
		delete(s.processes, identity)
		delete(s.operations, operationID)
		return nil
	default:
		return ErrProcessNotRunning
	}
}

// Forget releases a confirmed-exited process record and closes its retained
// OS boundary handle. Host callers must first complete their platform-specific
// containment inspection and durable cleanup decision. A live or ambiguous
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
		if record.process.boundary != nil {
			if err := record.process.boundary.Close(); err != nil {
				return fmt.Errorf("close released Plugin worker boundary: %w", err)
			}
		}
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
