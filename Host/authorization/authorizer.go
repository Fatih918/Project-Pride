// Package authorization implements Host-owned authorization for credential
// key operations. Grants are created only by trusted Host lifecycle code.
package authorization

import (
	"context"
	"errors"
	"strings"
	"sync"
	"unicode/utf8"

	"pride-host/credentialkeys"
)

var (
	ErrInvalidGrant  = errors.New("invalid credential authorization grant")
	ErrNotAuthorized = errors.New("workload is not authorized for credential reference")
)

type grantKey struct {
	installationID string
	workloadID     string
	purpose        uint32
	credentialRef  string
}

// Grant is one exact, durable ownership projection into runtime authorization.
// RegistrationID is intentionally absent: grants belong to logical workloads,
// not ephemeral process registrations.
type Grant struct {
	InstallationID string
	WorkloadID     string
	Purpose        uint32
	CredentialRef  string
}

// Authorizer is an in-memory, fail-closed authorization registry. Grants are
// installation- and workload-scoped; ephemeral process registration IDs are
// deliberately excluded so a trusted launcher can re-register a workload
// after Host restart without silently changing its resource permissions.
type Authorizer struct {
	mu     sync.RWMutex
	grants map[grantKey]struct{}
}

func NewAuthorizer() *Authorizer {
	return &Authorizer{grants: make(map[grantKey]struct{})}
}

// GrantCredentialRef grants one exact credential reference to one workload.
// This method is a Host control-plane operation and must never be exposed to
// workload RPC callers. The caller must derive principal from trusted Host
// registration state and establish resource ownership before granting.
func (a *Authorizer) GrantCredentialRef(ctx context.Context, principal credentialkeys.Principal, purpose uint32, credentialRef string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a == nil || !validPrincipal(principal) || purpose != credentialkeys.PurposeAICredentialStorage || !validCredentialRef(credentialRef) {
		return ErrInvalidGrant
	}
	key := grantKey{
		installationID: principal.InstallationID,
		workloadID:     principal.WorkloadID,
		purpose:        purpose,
		credentialRef:  credentialRef,
	}
	a.mu.Lock()
	if a.grants == nil {
		a.grants = make(map[grantKey]struct{})
	}
	a.grants[key] = struct{}{}
	a.mu.Unlock()
	return nil
}

// RevokeCredentialRef removes one exact grant. Revocation is idempotent.
func (a *Authorizer) RevokeCredentialRef(ctx context.Context, principal credentialkeys.Principal, purpose uint32, credentialRef string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a == nil || !validPrincipal(principal) || purpose != credentialkeys.PurposeAICredentialStorage || !validCredentialRef(credentialRef) {
		return ErrInvalidGrant
	}
	key := grantKey{
		installationID: principal.InstallationID,
		workloadID:     principal.WorkloadID,
		purpose:        purpose,
		credentialRef:  credentialRef,
	}
	a.mu.Lock()
	delete(a.grants, key)
	a.mu.Unlock()
	return nil
}

// ReplaceGrants atomically replaces the complete runtime authorization
// snapshot. Callers must pass a complete, trusted projection of ledger records;
// an empty slice intentionally clears every grant. Validation happens before
// the lock is acquired, so an invalid snapshot never partially changes policy.
func (a *Authorizer) ReplaceGrants(ctx context.Context, grants []Grant) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a == nil {
		return ErrInvalidGrant
	}

	next := make(map[grantKey]struct{}, len(grants))
	for _, grant := range grants {
		if !validText(grant.InstallationID) ||
			!validText(grant.WorkloadID) ||
			grant.Purpose != credentialkeys.PurposeAICredentialStorage ||
			!validCredentialRef(grant.CredentialRef) {
			return ErrInvalidGrant
		}
		key := grantKey{
			installationID: grant.InstallationID,
			workloadID:     grant.WorkloadID,
			purpose:        grant.Purpose,
			credentialRef:  grant.CredentialRef,
		}
		if _, exists := next[key]; exists {
			return ErrInvalidGrant
		}
		next[key] = struct{}{}
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	a.mu.Lock()
	a.grants = next
	a.mu.Unlock()
	return nil
}

// Authorize implements credentialkeys.Authorizer. RegistrationID is required
// as evidence that the caller came through Host identity resolution, but the
// durable grant is bound to installation/workload rather than a transient
// process registration.
func (a *Authorizer) Authorize(ctx context.Context, principal credentialkeys.Principal, purpose uint32, credentialRef string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a == nil || !validPrincipal(principal) || purpose != credentialkeys.PurposeAICredentialStorage || !validCredentialRef(credentialRef) {
		return ErrNotAuthorized
	}
	key := grantKey{
		installationID: principal.InstallationID,
		workloadID:     principal.WorkloadID,
		purpose:        purpose,
		credentialRef:  credentialRef,
	}
	a.mu.RLock()
	_, allowed := a.grants[key]
	a.mu.RUnlock()
	if !allowed {
		return ErrNotAuthorized
	}
	return nil
}

func validPrincipal(p credentialkeys.Principal) bool {
	return validText(p.RegistrationID) && validText(p.InstallationID) && validText(p.WorkloadID)
}

func validCredentialRef(ref string) bool {
	return len(ref) <= 65535 && utf8.ValidString(ref) && strings.TrimSpace(ref) == ref && ref != "" && !strings.ContainsRune(ref, 0)
}

func validText(value string) bool {
	return value != "" && len(value) <= 256 && utf8.ValidString(value) && strings.TrimSpace(value) == value && !strings.ContainsRune(value, 0)
}
