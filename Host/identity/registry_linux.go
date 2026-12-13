//go:build linux

// Package identity owns the in-memory registry that binds kernel-captured
// process evidence to Host-issued workload registrations.
package identity

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sync"

	"pride-host/ipc"
)

var (
	ErrInvalidRegistration = errors.New("invalid Host workload registration")
	ErrRegistrationConflict = errors.New("Host workload registration conflicts with an active registration")
	ErrRegistrationNotFound = errors.New("Host workload registration not found")
	ErrPeerNotRegistered = errors.New("Linux IPC peer has no matching active Host registration")
	ErrRegistrationRevoked = errors.New("Host workload registration is revoked")
)

var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Registration is issued by the trusted Host process launcher after it has
// captured the launched process identity. Never construct it from RPC input.
type Registration struct {
	ID string
	InstallationID string
	WorkloadID string
	PID int
	UID uint32
	GID uint32
	BootID string
	ProcessGeneration string
	ExecutableIdentity string
	ExecutableSHA256 string
	CgroupPath string
}

// Principal contains only Host-issued logical identifiers. Peer PID/UID/GID
// and executable/cgroup claims are deliberately not copied into the principal.
type Principal struct {
	RegistrationID string
	InstallationID string
	WorkloadID string
}

type record struct {
	registration Registration
	revoked bool
}

// Registry is process-local by design: registrations represent live processes
// and must be re-established by the trusted launcher after Host restart.
type Registry struct {
	mu sync.RWMutex
	byID map[string]record
	byProcess map[string]string
}

func NewRegistry() *Registry {
	return &Registry{byID: make(map[string]record), byProcess: make(map[string]string)}
}

// NewRegistrationID creates an opaque Host-side registration identifier.
func NewRegistrationID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil { return "", fmt.Errorf("generate registration ID: %w", err) }
	return hex.EncodeToString(raw[:]), nil
}

// Register records evidence captured by a trusted Host launcher. The caller
// must not accept Registration fields from an untrusted workload or RPC.
func (r *Registry) Register(reg Registration) error {
	if r == nil || !validRegistration(reg) { return ErrInvalidRegistration }
	processKey := processKey(reg.BootID, reg.ProcessGeneration, reg.PID)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.byID[reg.ID]; exists { return ErrRegistrationConflict }
	if existingID, exists := r.byProcess[processKey]; exists {
		if existing, ok := r.byID[existingID]; ok && !existing.revoked {
			return ErrRegistrationConflict
		}
	}
	r.byID[reg.ID] = record{registration: reg}
	r.byProcess[processKey] = reg.ID
	return nil
}

// Resolve maps kernel-derived peer evidence to exactly one active Host
// registration. It never trusts a caller-provided workload or registration ID.
func (r *Registry) Resolve(evidence ipc.PeerEvidence) (Principal, error) {
	if r == nil || !validEvidence(evidence) { return Principal{}, ErrPeerNotRegistered }
	processKey := processKey(evidence.BootID, evidence.ProcessGeneration, evidence.PID)
	r.mu.RLock()
	regID, exists := r.byProcess[processKey]
	if !exists {
		r.mu.RUnlock()
		return Principal{}, ErrPeerNotRegistered
	}
	entry, exists := r.byID[regID]
	r.mu.RUnlock()
	if !exists || entry.revoked { return Principal{}, ErrPeerNotRegistered }
	reg := entry.registration
	if !matches(reg, evidence) { return Principal{}, ErrPeerNotRegistered }
	return Principal{RegistrationID:reg.ID, InstallationID:reg.InstallationID, WorkloadID:reg.WorkloadID}, nil
}

// Revoke makes a registration unusable immediately. Re-registration requires
// a new Host-issued registration ID and fresh launch evidence.
func (r *Registry) Revoke(registrationID string) error {
	if r == nil || registrationID == "" { return ErrInvalidRegistration }
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, exists := r.byID[registrationID]
	if !exists { return ErrRegistrationNotFound }
	if entry.revoked { return nil }
	entry.revoked = true
	return nil
}

func validRegistration(reg Registration) bool {
	return reg.ID != "" && reg.InstallationID != "" && reg.WorkloadID != "" &&
		reg.PID > 0 && reg.BootID != "" && reg.ProcessGeneration != "" &&
		reg.ExecutableIdentity != "" && digestPattern.MatchString(reg.ExecutableSHA256) &&
		reg.CgroupPath != "" && reg.CgroupPath[0] == '/' && reg.CgroupPath[ len(reg.CgroupPath)-1 ] != '/'
}

func validEvidence(e ipc.PeerEvidence) bool {
	return e.PID > 0 && e.BootID != "" && e.ProcessGeneration != "" &&
		e.ExecutableIdentity != "" && digestPattern.MatchString(e.ExecutableSHA256) &&
		e.CgroupPath != "" && e.CgroupPath[0] == '/' && e.CgroupPath[len(e.CgroupPath)-1] != '/'
}

func matches(reg Registration, evidence ipc.PeerEvidence) bool {
	return reg.PID == evidence.PID && reg.UID == evidence.UID && reg.GID == evidence.GID &&
		reg.BootID == evidence.BootID && reg.ProcessGeneration == evidence.ProcessGeneration &&
		reg.ExecutableIdentity == evidence.ExecutableIdentity &&
		reg.ExecutableSHA256 == evidence.ExecutableSHA256 && reg.CgroupPath == evidence.CgroupPath
}

func processKey(bootID, generation string, pid int) string {
	return fmt.Sprintf("%s:%s:%d", bootID, generation, pid)
}
