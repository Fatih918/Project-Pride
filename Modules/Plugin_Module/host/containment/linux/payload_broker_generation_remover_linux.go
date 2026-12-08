//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
)

var ErrPayloadBrokerGenerationRemoval = errors.New("payload broker generation removal failed")

type payloadBrokerRecoveryCgroupBackend interface {
	RemoveContext(context.Context, string, string) error
}

// SystemdPayloadBrokerGenerationRemover is the concrete offline cleanup
// adapter. It accepts only a durable revoked binding, derives the generation
// name from immutable identity, and operates beneath the exact inactive Host
// unit ControlGroup.
type SystemdPayloadBrokerGenerationRemover struct {
	reader     SystemdUnitReader
	cgroupRoot string
	backend    payloadBrokerRecoveryCgroupBackend
}

func NewSystemdPayloadBrokerGenerationRemover(
	reader SystemdUnitReader,
	cgroupRoot string,
) (*SystemdPayloadBrokerGenerationRemover, error) {
	if reader == nil || !validAbsoluteCleanPath(cgroupRoot) || cgroupRoot == "/" {
		return nil, ErrPayloadBrokerGenerationRemoval
	}
	return &SystemdPayloadBrokerGenerationRemover{
		reader: reader, cgroupRoot: cgroupRoot, backend: osSystemdRuntimeCgroupBackend{},
	}, nil
}

func newSystemdPayloadBrokerGenerationRemover(
	reader SystemdUnitReader,
	cgroupRoot string,
	backend payloadBrokerRecoveryCgroupBackend,
) (*SystemdPayloadBrokerGenerationRemover, error) {
	remover, err := NewSystemdPayloadBrokerGenerationRemover(reader, cgroupRoot)
	if err != nil || backend == nil {
		return nil, ErrPayloadBrokerGenerationRemoval
	}
	remover.backend = backend
	return remover, nil
}

func (r *SystemdPayloadBrokerGenerationRemover) RemoveGeneration(
	ctx context.Context,
	binding CgroupBinding,
) error {
	if r == nil || r.reader == nil || r.backend == nil || ctx == nil ||
		binding.Validate() != nil || binding.State != CgroupBindingRevoked || binding.Removed ||
		binding.DeploymentMode != DeploymentSystemdService ||
		!validSystemdServiceName(binding.ManagerUnit) {
		return ErrPayloadBrokerGenerationRemoval
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	before, err := r.reader.ReadUnit(ctx, binding.ManagerUnit)
	if err != nil || !validOwnerDeathSystemdUnit(before, binding.ManagerUnit) {
		return errors.Join(ErrPayloadBrokerGenerationRemoval, err)
	}
	if err := validateOwnerDeathBindingPath(binding, before.ControlGroup); err != nil {
		return errors.Join(ErrPayloadBrokerGenerationRemoval, err)
	}
	request := CgroupProvisionRequest{
		Identity: binding.Identity, OperationID: binding.OperationID,
		HostSessionID: binding.HostSessionID, Generation: binding.Generation,
		DeploymentMode: binding.DeploymentMode, ManagerUnit: binding.ManagerUnit,
	}
	runtimeName := runtimeCgroupName(request)
	serviceRoot := path.Join(r.cgroupRoot, strings.TrimPrefix(before.ControlGroup, "/"))
	if err := r.backend.RemoveContext(ctx, serviceRoot, runtimeName); err != nil {
		return fmt.Errorf("%w: remove exact runtime cgroup %q: %v",
			ErrPayloadBrokerGenerationRemoval, runtimeName, err)
	}
	after, err := r.reader.ReadUnit(ctx, binding.ManagerUnit)
	if err != nil || !sameOwnerDeathSystemdUnit(before, after) {
		return errors.Join(ErrPayloadBrokerGenerationRemoval, err)
	}
	return ctx.Err()
}

func validOwnerDeathHostState(unit SystemdUnitSnapshot, expectedName string) bool {
	return unit.Name == expectedName &&
		(unit.ActiveState == "inactive" || unit.ActiveState == "failed") &&
		unit.MainPID == 0 && unit.Delegate &&
		hasRequiredControllers(unit.DelegateControllers)
}

func validOwnerDeathSystemdUnit(unit SystemdUnitSnapshot, expectedName string) bool {
	return validOwnerDeathHostState(unit, expectedName) &&
		validAbsoluteCleanPath(unit.ControlGroup)
}

func sameOwnerDeathSystemdUnit(before, after SystemdUnitSnapshot) bool {
	return validOwnerDeathHostState(after, before.Name) &&
		(after.ControlGroup == "" || before.ControlGroup == after.ControlGroup) &&
		sameControllerSet(before.DelegateControllers, after.DelegateControllers)
}

var _ PayloadBrokerGenerationRemover = (*SystemdPayloadBrokerGenerationRemover)(nil)
