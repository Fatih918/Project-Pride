//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"pride-plugin-module/lifecycle"
)

var (
	ErrCgroupProvisioningInvalid  = errors.New("invalid Linux cgroup provisioning request")
	ErrCgroupProvisioningConflict = errors.New("Linux cgroup provisioning conflicts with an existing binding")
	ErrCgroupProvisioningRollback = errors.New("Linux cgroup provisioning rollback failed")
)

// CgroupProvisionRequest is assembled exclusively by trusted Host composition.
// It deliberately contains no caller-supplied cgroup path.
type CgroupProvisionRequest struct {
	Identity       lifecycle.RuntimeIdentity
	OperationID    string
	HostSessionID  string
	Generation     int64
	DeploymentMode DeploymentMode
	ManagerUnit    string
	ResourceLimits CgroupResourceLimits
}

func (r CgroupProvisionRequest) Validate() error {
	if r.Identity.Validate() != nil ||
		strings.TrimSpace(r.OperationID) == "" || len(r.OperationID) > 128 ||
		strings.TrimSpace(r.HostSessionID) == "" || len(r.HostSessionID) > 128 ||
		r.Generation < 0 ||
		(r.DeploymentMode != DeploymentSystemdService && r.DeploymentMode != DeploymentDesktop) ||
		r.ResourceLimits.Validate() != nil {
		return ErrCgroupProvisioningInvalid
	}
	if r.DeploymentMode == DeploymentSystemdService {
		if !validSystemdServiceName(r.ManagerUnit) {
			return ErrCgroupProvisioningInvalid
		}
	} else if r.ManagerUnit != "" {
		return ErrCgroupProvisioningInvalid
	}
	return nil
}

// ProvisionedCgroup is a manager-issued result. RelativePath must be generated
// by the trusted manager, never copied from Plugin input or a runtime request.
type ProvisionedCgroup struct {
	RelativePath string
	ManagerUnit  string
}

// CgroupProvisioningManager owns the actual OS-specific cgroup lifecycle.
// Provision must create the complete runtime boundary before returning.
// Verify must read back effective manager/kernel state. Remove must be
// generation-scoped and idempotent, and must never remove an unowned path.
type CgroupProvisioningManager interface {
	Provision(context.Context, CgroupProvisionRequest) (ProvisionedCgroup, error)
	Verify(context.Context, CgroupProvisionRequest, ProvisionedCgroup) error
	Remove(context.Context, CgroupProvisionRequest, ProvisionedCgroup) error
}

// CgroupBindingProvisioner coordinates manager provisioning and durable
// authority publication. A READY binding is written only after manager
// verification succeeds. Failed publication triggers best-effort rollback.
type CgroupBindingProvisioner struct {
	store   CgroupBindingStore
	manager CgroupProvisioningManager
	now     func() time.Time
}

func NewCgroupBindingProvisioner(store CgroupBindingStore, manager CgroupProvisioningManager) (*CgroupBindingProvisioner, error) {
	if store == nil || manager == nil {
		return nil, ErrCgroupProvisioningInvalid
	}
	return &CgroupBindingProvisioner{store: store, manager: manager, now: time.Now}, nil
}

// ProvisionAndBind creates and verifies the manager-owned boundary, then
// publishes its durable binding. Existing READY bindings block replacement;
// callers must complete cleanup/revocation before provisioning a new generation.
func (p *CgroupBindingProvisioner) ProvisionAndBind(ctx context.Context, request CgroupProvisionRequest) (CgroupBinding, error) {
	if p == nil || p.store == nil || p.manager == nil || ctx == nil || request.Validate() != nil {
		return CgroupBinding{}, ErrCgroupProvisioningInvalid
	}
	if err := ctx.Err(); err != nil {
		return CgroupBinding{}, err
	}

	generation := int64(1)
	previous, err := p.store.GetLatest(ctx, request.Identity.InstanceID)
	if err == nil {
		if previous.Validate() != nil || previous.State == CgroupBindingReady {
			return CgroupBinding{}, ErrCgroupProvisioningConflict
		}
		if previous.State == CgroupBindingRevoked && !previous.Removed {
			previousRequest := CgroupProvisionRequest{
				Identity: previous.Identity, OperationID: previous.OperationID,
				HostSessionID: previous.HostSessionID, Generation: previous.Generation,
				DeploymentMode: previous.DeploymentMode, ManagerUnit: previous.ManagerUnit,
			}
			previousCgroup := ProvisionedCgroup{
				RelativePath: previous.RelativePath, ManagerUnit: previous.ManagerUnit,
			}
			if err := p.manager.Remove(ctx, previousRequest, previousCgroup); err != nil {
				return CgroupBinding{}, fmt.Errorf("%w: previous generation removal failed: %v",
					ErrCgroupProvisioningConflict, err)
			}
			if err := p.store.MarkRemoved(ctx, previous.Identity.InstanceID, previous.Generation, previous.Revision); err != nil {
				latest, readErr := p.store.GetLatest(ctx, previous.Identity.InstanceID)
				if readErr != nil || latest.Generation != previous.Generation ||
					latest.State != CgroupBindingRevoked || !latest.Removed {
					return CgroupBinding{}, errors.Join(ErrCgroupProvisioningConflict, err)
				}
				previous = latest
			} else {
				previous.Removed = true
				previous.Revision++
			}
		}
		generation = previous.Generation + 1
	} else if !errors.Is(err, ErrCgroupBindingMissing) {
		return CgroupBinding{}, fmt.Errorf("read previous cgroup binding: %w", err)
	}
	request.Generation = generation
	if err := request.Validate(); err != nil {
		return CgroupBinding{}, err
	}

	provisioned, err := p.manager.Provision(ctx, request)
	if err != nil {
		return CgroupBinding{}, fmt.Errorf("provision Linux cgroup boundary: %w", err)
	}
	if !validCgroupRelativePath(provisioned.RelativePath) || provisioned.ManagerUnit != request.ManagerUnit {
		return CgroupBinding{}, p.rollback(ctx, request, provisioned, ErrCgroupProvisioningInvalid)
	}
	if err := ctx.Err(); err != nil {
		return CgroupBinding{}, p.rollback(context.WithoutCancel(ctx), request, provisioned, err)
	}
	if err := p.manager.Verify(ctx, request, provisioned); err != nil {
		return CgroupBinding{}, p.rollback(context.WithoutCancel(ctx), request, provisioned, fmt.Errorf("verify provisioned Linux cgroup boundary: %w", err))
	}
	if err := ctx.Err(); err != nil {
		return CgroupBinding{}, p.rollback(context.WithoutCancel(ctx), request, provisioned, err)
	}

	now := p.now().UTC()
	binding := CgroupBinding{
		Identity: request.Identity, OperationID: request.OperationID,
		HostSessionID: request.HostSessionID, Generation: request.Generation, Revision: 1,
		DeploymentMode: request.DeploymentMode, ManagerUnit: provisioned.ManagerUnit,
		RelativePath: provisioned.RelativePath, State: CgroupBindingReady,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := p.store.Create(ctx, binding); err != nil {
		return CgroupBinding{}, p.rollback(context.WithoutCancel(ctx), request, provisioned, fmt.Errorf("persist verified Linux cgroup binding: %w", err))
	}
	return binding, nil
}

func (p *CgroupBindingProvisioner) rollback(ctx context.Context, request CgroupProvisionRequest, provisioned ProvisionedCgroup, cause error) error {
	if err := p.manager.Remove(ctx, request, provisioned); err != nil {
		return errors.Join(cause, fmt.Errorf("%w: %v", ErrCgroupProvisioningRollback, err))
	}
	return cause
}

// AbortStartAttempt revokes and removes the latest generation after a Runtime
// Start attempt fails before ownership is handed to a running worker. The
// manager terminates only the exact revoked generation, waits for recursive
// emptiness, and then removes the Host-derived path. A revoked binding
// is retained as durable evidence if removal fails, allowing an idempotent
// retry without restoring launch authority.
func (p *CgroupBindingProvisioner) AbortStartAttempt(
	ctx context.Context,
	identity lifecycle.RuntimeIdentity,
	operationID string,
	hostSessionID string,
) error {
	if p == nil || p.store == nil || p.manager == nil || ctx == nil ||
		identity.Validate() != nil || strings.TrimSpace(operationID) == "" || len(operationID) > 128 ||
		strings.TrimSpace(hostSessionID) == "" || len(hostSessionID) > 128 {
		return ErrCgroupProvisioningInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	binding, err := p.store.GetLatest(ctx, identity.InstanceID)
	if errors.Is(err, ErrCgroupBindingMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	if binding.Validate() != nil {
		return ErrCgroupBindingInvalid
	}
	if binding.Identity != identity || binding.OperationID != operationID ||
		binding.HostSessionID != hostSessionID {
		return ErrCgroupProvisioningConflict
	}
	request := CgroupProvisionRequest{
		Identity: binding.Identity, OperationID: binding.OperationID,
		HostSessionID: binding.HostSessionID, Generation: binding.Generation,
		DeploymentMode: binding.DeploymentMode, ManagerUnit: binding.ManagerUnit,
	}
	provisioned := ProvisionedCgroup{RelativePath: binding.RelativePath, ManagerUnit: binding.ManagerUnit}
	if binding.Removed {
		return nil
	}
	switch binding.State {
	case CgroupBindingReady:
		if err := p.store.Revoke(ctx, identity.InstanceID, binding.Generation, binding.Revision); err != nil {
			latest, readErr := p.store.GetLatest(ctx, identity.InstanceID)
			if readErr != nil || latest.Generation != binding.Generation || latest.State != CgroupBindingRevoked {
				return fmt.Errorf("revoke failed-start cgroup binding: %w", err)
			}
		}
	case CgroupBindingRevoked:
		// Continue with idempotent manager removal.
	default:
		return ErrCgroupProvisioningConflict
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.manager.Remove(ctx, request, provisioned); err != nil {
		return fmt.Errorf("remove revoked failed-start cgroup boundary: %w", err)
	}
	latest, err := p.store.GetLatest(ctx, identity.InstanceID)
	if err != nil {
		return fmt.Errorf("read revoked cgroup binding after removal: %w", err)
	}
	if latest.Generation != binding.Generation || latest.State != CgroupBindingRevoked {
		return ErrCgroupProvisioningConflict
	}
	if latest.Removed {
		return nil
	}
	if err := p.store.MarkRemoved(ctx, identity.InstanceID, latest.Generation, latest.Revision); err != nil {
		return fmt.Errorf("persist verified cgroup removal: %w", err)
	}
	return nil
}
