package runtimeattachment

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrInvalidRecord     = errors.New("invalid runtime attachment record")
	ErrNotFound          = errors.New("runtime attachment not found")
	ErrConflict          = errors.New("runtime attachment revision conflict")
	ErrInvalidTransition = errors.New("invalid runtime attachment state transition")
	ErrSchemaVersion     = errors.New("unsupported runtime attachment schema version")
)

const (
	StatePreparing     = "PREPARING"
	StateSpawned       = "SPAWNED"
	StateAuthenticated = "AUTHENTICATED"
	StateReleasing     = "RELEASING"
	StateReleased      = "RELEASED"
	StateUnknown       = "UNKNOWN"
	MaxActiveRecords   = 256
)

type RuntimeIdentity struct {
	InstanceID     string
	PluginID       string
	PluginVersion  string
	ArtifactSHA256 string
}

func (i RuntimeIdentity) Validate() error {
	if strings.TrimSpace(i.InstanceID) == "" || len(i.InstanceID) > 128 ||
		strings.TrimSpace(i.PluginID) == "" || len(i.PluginID) > 128 ||
		strings.TrimSpace(i.PluginVersion) == "" || len(i.PluginVersion) > 128 ||
		len(i.ArtifactSHA256) != 64 || strings.ToLower(i.ArtifactSHA256) != i.ArtifactSHA256 {
		return ErrInvalidRecord
	}
	for _, c := range i.ArtifactSHA256 {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return ErrInvalidRecord
		}
	}
	return nil
}

// ProcessLocator is host-owned, platform-specific evidence. PID is only a
// lookup hint; ProcessGeneration, OSIdentity, and ExecutableIdentity must be
// independently verified against the live process before reattachment.
type ProcessLocator struct {
	PID                int64
	ProcessGeneration  string
	OSIdentity         string
	ExecutableIdentity string
}

func (p ProcessLocator) Validate(required bool) error {
	empty := p.PID == 0 && p.ProcessGeneration == "" && p.OSIdentity == "" && p.ExecutableIdentity == ""
	if empty && !required {
		return nil
	}
	if p.PID <= 0 || p.PID > 1<<32-1 ||
		strings.TrimSpace(p.ProcessGeneration) == "" || len(p.ProcessGeneration) > 256 ||
		strings.TrimSpace(p.OSIdentity) == "" || len(p.OSIdentity) > 256 ||
		strings.TrimSpace(p.ExecutableIdentity) == "" || len(p.ExecutableIdentity) > 512 {
		return ErrInvalidRecord
	}
	return nil
}

type Record struct {
	Identity             RuntimeIdentity
	State                string
	AttachmentGeneration int64
	Revision             int64
	Platform             string
	HostSessionID        string
	Process              ProcessLocator
	WorkspaceLocator     string
	EndpointLocator      string
	LaunchOperationID    string
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

func (r Record) Validate() error {
	if r.Identity.Validate() != nil || !validState(r.State) || r.AttachmentGeneration < 1 || r.Revision < 1 ||
		(r.Platform != "linux" && r.Platform != "darwin" && r.Platform != "windows") ||
		strings.TrimSpace(r.HostSessionID) == "" || len(r.HostSessionID) > 128 ||
		strings.TrimSpace(r.WorkspaceLocator) == "" || len(r.WorkspaceLocator) > 1024 ||
		strings.TrimSpace(r.EndpointLocator) == "" || len(r.EndpointLocator) > 1024 ||
		strings.TrimSpace(r.LaunchOperationID) == "" || len(r.LaunchOperationID) > 128 ||
		r.CreatedAt.IsZero() || r.UpdatedAt.IsZero() || r.UpdatedAt.Before(r.CreatedAt) {
		return ErrInvalidRecord
	}
	if r.Process.Validate(r.State == StateSpawned || r.State == StateAuthenticated || r.State == StateReleasing) != nil {
		return ErrInvalidRecord
	}
	return nil
}

func validState(s string) bool {
	switch s {
	case StatePreparing, StateSpawned, StateAuthenticated, StateReleasing, StateReleased, StateUnknown:
		return true
	default:
		return false
	}
}

func validTransition(from, to string) bool {
	if from == to {
		return from != StateReleased
	}
	switch from {
	case StatePreparing:
		return to == StateSpawned || to == StateUnknown || to == StateReleased
	case StateSpawned:
		return to == StateAuthenticated || to == StateReleasing || to == StateUnknown
	case StateAuthenticated:
		return to == StateReleasing || to == StateUnknown
	case StateReleasing:
		return to == StateReleased || to == StateUnknown
	case StateUnknown:
		return to == StateAuthenticated || to == StateReleasing || to == StateReleased
	default:
		return false
	}
}

type ProcessHandle interface {
	PID() int64
}

type ProcessPresence string

const (
	ProcessPresent ProcessPresence = "PRESENT"
	ProcessAbsent  ProcessPresence = "ABSENT"
	ProcessUnknown ProcessPresence = "UNKNOWN"
)

// ProcessIdentityPort is implemented by the trusted host for each supported
// operating system. Capture must bind the live process handle to a kernel-
// derived process generation, effective OS identity, and executable identity.
// Verify must treat PID only as a lookup hint and return UNKNOWN whenever exact
// process-generation verification is unavailable or ambiguous.
type ProcessIdentityPort interface {
	Capture(context.Context, ProcessHandle, string) (ProcessLocator, error)
	Verify(context.Context, ProcessLocator) (ProcessPresence, error)
}

type Repository interface {
	Create(context.Context, Record) error
	Get(context.Context, string) (Record, error)
	ListActive(context.Context, int) ([]Record, error)
	// CompareAndSwap requires the expected mutable repository Revision; it must not
	// use AttachmentGeneration as a concurrency token.
	CompareAndSwap(context.Context, Record, int64) error
}

func validateListLimit(limit int) error {
	if limit < 1 || limit > MaxActiveRecords {
		return fmt.Errorf("%w: invalid list limit", ErrInvalidRecord)
	}
	return nil
}
