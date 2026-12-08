//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
)

var ErrPayloadBrokerOwnerDeathRecovery = errors.New("payload broker owner-death recovery failed")

// PayloadBrokerRecoveryLock serializes recovery with Host startup and runtime
// lifecycle mutations. Implementations must acquire the same persistent
// cross-process lock used by the Host and must not delete its lock file.
type PayloadBrokerRecoveryLock interface {
	Acquire(context.Context) (func() error, error)
}

// PayloadBrokerGenerationRemover must terminate the exact binding generation,
// verify the complete runtime subtree is empty, and only then remove its
// cgroups. It must use descriptor-relative no-follow traversal and must not
// accept paths or PIDs from outside the durable binding.
type PayloadBrokerGenerationRemover interface {
	RemoveGeneration(context.Context, CgroupBinding) error
}

// PayloadBrokerBindingRecoveryStore exposes only the two monotonic state
// transitions required by owner-death recovery. It deliberately excludes
// Create and schema migration capabilities.
type PayloadBrokerBindingRecoveryStore interface {
	Revoke(context.Context, string, int64, int64) error
	MarkRemoved(context.Context, string, int64, int64) error
}

// PayloadBrokerOwnerDeathRecovery is a separate recovery authority. It is not
// used by normal broker requests and must never be wired into their resolver.
type PayloadBrokerOwnerDeathRecovery struct {
	lock     PayloadBrokerRecoveryLock
	bindings CgroupBindingLister
	store    PayloadBrokerBindingRecoveryStore
	units    SystemdUnitReader
	remover  PayloadBrokerGenerationRemover
	unit     string
}

func NewPayloadBrokerOwnerDeathRecovery(
	lock PayloadBrokerRecoveryLock,
	bindings CgroupBindingLister,
	store PayloadBrokerBindingRecoveryStore,
	units SystemdUnitReader,
	remover PayloadBrokerGenerationRemover,
	hostUnit string,
) (*PayloadBrokerOwnerDeathRecovery, error) {
	if lock == nil || bindings == nil || store == nil || units == nil || remover == nil ||
		!validSystemdServiceName(hostUnit) {
		return nil, ErrPayloadBrokerOwnerDeathRecovery
	}
	return &PayloadBrokerOwnerDeathRecovery{
		lock: lock, bindings: bindings, store: store, units: units,
		remover: remover, unit: hostUnit,
	}, nil
}

// Recover processes only the latest durable generation for each runtime. The
// exact Host unit must be inactive or failed with MainPID=0 while the shared
// recovery lock is held.
// READY authority is revoked before termination; REMOVED is recorded only
// after the remover has proved the generation empty and removed it.
func (r *PayloadBrokerOwnerDeathRecovery) Recover(ctx context.Context) error {
	if r == nil || ctx == nil {
		return ErrPayloadBrokerOwnerDeathRecovery
	}
	release, err := r.lock.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("%w: acquire Host lifecycle lock: %v", ErrPayloadBrokerOwnerDeathRecovery, err)
	}
	if release == nil {
		return ErrPayloadBrokerOwnerDeathRecovery
	}
	defer func() { _ = release() }()
	if err := ctx.Err(); err != nil {
		return err
	}

	unit, err := r.units.ReadUnit(ctx, r.unit)
	if err != nil || !validOwnerDeathHostState(unit, r.unit) {
		return errors.Join(ErrPayloadBrokerOwnerDeathRecovery, err)
	}
	bindings, err := r.bindings.ListLatest(ctx)
	if err != nil {
		return fmt.Errorf("%w: list latest runtime bindings: %v", ErrPayloadBrokerOwnerDeathRecovery, err)
	}
	for _, binding := range bindings {
		if err := ctx.Err(); err != nil {
			return err
		}
		if binding.Validate() != nil {
			return ErrPayloadBrokerOwnerDeathRecovery
		}
		if binding.DeploymentMode != DeploymentSystemdService || binding.ManagerUnit != r.unit || binding.Removed {
			continue
		}
		if !validAbsoluteCleanPath(unit.ControlGroup) {
			return fmt.Errorf("%w: Host unit has no cgroup path for a pending runtime generation", ErrPayloadBrokerOwnerDeathRecovery)
		}
		if err := validateOwnerDeathBindingPath(binding, unit.ControlGroup); err != nil {
			return err
		}
		if binding.State == CgroupBindingReady {
			if err := r.store.Revoke(ctx, binding.Identity.InstanceID, binding.Generation, binding.Revision); err != nil {
				return fmt.Errorf("%w: revoke generation %q: %v", ErrPayloadBrokerOwnerDeathRecovery, binding.Identity.InstanceID, err)
			}
			binding.State = CgroupBindingRevoked
			binding.Revision++
		}
		if binding.State != CgroupBindingRevoked {
			return ErrPayloadBrokerOwnerDeathRecovery
		}
		if err := r.remover.RemoveGeneration(ctx, binding); err != nil {
			return fmt.Errorf("%w: remove generation %q: %v", ErrPayloadBrokerOwnerDeathRecovery, binding.Identity.InstanceID, err)
		}
		if err := r.store.MarkRemoved(ctx, binding.Identity.InstanceID, binding.Generation, binding.Revision); err != nil {
			return fmt.Errorf("%w: record removed generation %q: %v", ErrPayloadBrokerOwnerDeathRecovery, binding.Identity.InstanceID, err)
		}
	}
	return nil
}

func validateOwnerDeathBindingPath(binding CgroupBinding, controlGroup string) error {
	if binding.Validate() != nil || !validAbsoluteCleanPath(controlGroup) ||
		binding.DeploymentMode != DeploymentSystemdService || binding.ManagerUnit == "" {
		return ErrPayloadBrokerOwnerDeathRecovery
	}
	request := CgroupProvisionRequest{
		Identity: binding.Identity, OperationID: binding.OperationID,
		HostSessionID: binding.HostSessionID, Generation: binding.Generation,
		DeploymentMode: binding.DeploymentMode, ManagerUnit: binding.ManagerUnit,
	}
	runtimeName := runtimeCgroupName(request)
	expected := path.Join(strings.TrimPrefix(controlGroup, "/"), runtimeName, "bootstrap")
	if binding.RelativePath != expected {
		return fmt.Errorf("%w: binding generation does not belong to the exact Host unit cgroup", ErrPayloadBrokerOwnerDeathRecovery)
	}
	return nil
}

func hasRequiredControllers(controllers []string) bool {
	available := make(map[string]struct{}, len(controllers))
	for _, controller := range controllers {
		if !validControllerName(controller) {
			return false
		}
		if _, exists := available[controller]; exists {
			return false
		}
		available[controller] = struct{}{}
	}
	for _, required := range requiredControllers {
		if _, ok := available[required]; !ok {
			return false
		}
	}
	return true
}
