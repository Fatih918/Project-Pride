//go:build linux

package startup

import (
	"context"
	"errors"
	"fmt"

	"pride-plugin-module/discovery"
	containmentlinux "pride-plugin-module/host/containment/linux"
	"pride-plugin-module/registry"
)

var ErrSystemdHostPlacementRequired = errors.New("verified systemd Host placement is required before Plugin startup")

// InitializeSystemdHostWithRuntimeAttachmentRecovery is the Linux
// systemd-service startup entry point. It safely creates or verifies the
// host-control child, places the current Host process there, and enables the
// required delegated controllers before any Plugin recovery/reconciliation or
// discovery service is initialized.
//
// The caller must already hold startup.RecoveryLock for the complete Plugin
// subsystem lifetime. The active systemd unit must delegate the required
// controllers and permit the Host to create one child cgroup in its service
// subtree. This function is systemd-service only; desktop mode must use a distinct
// trusted placement authority.
func InitializeSystemdHostWithRuntimeAttachmentRecovery(
	ctx context.Context,
	reader containmentlinux.SystemdUnitReader,
	unitName string,
	installationRecoverer Recoverer,
	lifecycleRecoverer LifecycleRecoverer,
	attachmentRecoverer RuntimeAttachmentRecoverer,
	runtimeReconciler interface{ Reconcile(context.Context) error },
	repository registry.Repository,
) (*discovery.Service, containmentlinux.SystemdHostControlPlacement, error) {
	return initializeSystemdHostWithRuntimeAttachmentRecovery(
		ctx, installationRecoverer, lifecycleRecoverer, attachmentRecoverer,
		runtimeReconciler, repository,
		func(ctx context.Context) (containmentlinux.SystemdHostControlPlacement, error) {
			if _, err := containmentlinux.PrepareSystemdHostControl(ctx, reader, unitName); err != nil {
				return containmentlinux.SystemdHostControlPlacement{}, err
			}
			placement, err := containmentlinux.PlaceCurrentHostInSystemdControl(ctx, reader, unitName)
			if err != nil {
				return containmentlinux.SystemdHostControlPlacement{}, err
			}
			controllers, err := containmentlinux.EnableSystemdDelegatedControllers(ctx, reader, unitName)
			if err != nil {
				return containmentlinux.SystemdHostControlPlacement{}, err
			}
			if !controllers.Verified || controllers.ActivationAuthorized ||
				controllers.UnitName != placement.UnitName ||
				controllers.ServiceRoot != placement.ServiceRoot ||
				controllers.HostControl != placement.HostControl ||
				controllers.HostPID != placement.HostPID {
				return containmentlinux.SystemdHostControlPlacement{}, containmentlinux.ErrSystemdControllerEnablement
			}
			placement.ControllersEnabled = true
			placement.EnabledControllers = append([]string(nil), controllers.EnabledControllers...)
			if !placement.ControllersEnabled {
				return containmentlinux.SystemdHostControlPlacement{}, containmentlinux.ErrSystemdControllerEnablement
			}
			return placement, nil
		},
	)
}

type systemdHostPlacementFunc func(context.Context) (containmentlinux.SystemdHostControlPlacement, error)

func initializeSystemdHostWithRuntimeAttachmentRecovery(
	ctx context.Context,
	installationRecoverer Recoverer,
	lifecycleRecoverer LifecycleRecoverer,
	attachmentRecoverer RuntimeAttachmentRecoverer,
	runtimeReconciler interface{ Reconcile(context.Context) error },
	repository registry.Repository,
	place systemdHostPlacementFunc,
) (*discovery.Service, containmentlinux.SystemdHostControlPlacement, error) {
	if ctx == nil || installationRecoverer == nil || lifecycleRecoverer == nil ||
		attachmentRecoverer == nil || runtimeReconciler == nil || repository == nil || place == nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, ErrMissingDependency
	}
	if err := ctx.Err(); err != nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, err
	}

	placement, err := place(ctx)
	if err != nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, fmt.Errorf("%w: %v", ErrSystemdHostPlacementRequired, err)
	}
	if !placement.PlacementVerified || !placement.ControllersEnabled || placement.ActivationAuthorized ||
		!hasRequiredSystemdControllers(placement.EnabledControllers) ||
		placement.UnitName == "" || placement.ServiceRoot == "" ||
		placement.HostControl == "" || placement.HostPID <= 0 {
		return nil, containmentlinux.SystemdHostControlPlacement{}, ErrSystemdHostPlacementRequired
	}
	if err := ctx.Err(); err != nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, err
	}

	service, err := InitializeWithRuntimeAttachmentRecovery(
		ctx, installationRecoverer, lifecycleRecoverer, attachmentRecoverer,
		runtimeReconciler, repository,
	)
	if err != nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, err
	}
	return service, placement, nil
}

func hasRequiredSystemdControllers(controllers []string) bool {
	required := map[string]struct{}{
		"cpu": {}, "memory": {}, "pids": {}, "io": {},
	}
	if len(controllers) != len(required) {
		return false
	}
	for _, controller := range controllers {
		if _, ok := required[controller]; !ok {
			return false
		}
		delete(required, controller)
	}
	return len(required) == 0
}
