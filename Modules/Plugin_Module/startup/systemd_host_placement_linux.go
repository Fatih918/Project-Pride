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

// InitializeSystemdHostWithPayloadBrokerRuntime is the systemd-service
// startup entry point for the Linux payload broker integration. It completes
// verified Host placement and all recovery/reconciliation before starting the
// broker Host session. The session's fresh empty authorization snapshot is
// published before Plugin discovery is constructed or returned.
//
// The caller must retain the same brokerRuntime instance as the worker
// preparation, launch-boundary, operation-scoped release, and cleanup-state
// publisher adapter for the lifetime of the Host subsystem.
func InitializeSystemdHostWithPayloadBrokerRuntime(
	ctx context.Context,
	reader containmentlinux.SystemdUnitReader,
	unitName string,
	installationRecoverer Recoverer,
	lifecycleRecoverer LifecycleRecoverer,
	attachmentRecoverer RuntimeAttachmentRecoverer,
	runtimeReconciler interface{ Reconcile(context.Context) error },
	repository registry.Repository,
	brokerRuntime interface{ Start(context.Context) error },
) (*discovery.Service, containmentlinux.SystemdHostControlPlacement, error) {
	if brokerRuntime == nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, ErrMissingDependency
	}
	return initializeSystemdHostWithPayloadBrokerRuntime(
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
			return placement, nil
		},
		brokerRuntime.Start,
	)
}

// InitializeSystemdHostWithPayloadBrokerInstallation is the complete Linux
// systemd startup entry point when per-runtime OS identity provisioning is
// enabled. It reconciles installation/lifecycle/attachment/runtime state,
 // provisions Bootstrap and Payload identities from the verified persisted
// runtime inventory, and only then publishes the fresh broker Host session.
 // Discovery is not exposed if any stage fails.
func InitializeSystemdHostWithPayloadBrokerInstallation(
	ctx context.Context,
	reader containmentlinux.SystemdUnitReader,
	unitName string,
	installationRecoverer Recoverer,
	lifecycleRecoverer LifecycleRecoverer,
	attachmentRecoverer RuntimeAttachmentRecoverer,
	runtimeReconciler interface{ Reconcile(context.Context) error },
	identityReconciler interface{ ReconcileForStartup(context.Context) error },
	repository registry.Repository,
	brokerRuntime interface{ Start(context.Context) error },
) (*discovery.Service, containmentlinux.SystemdHostControlPlacement, error) {
	if identityReconciler == nil || brokerRuntime == nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, ErrMissingDependency
	}
	place := func(ctx context.Context) (containmentlinux.SystemdHostControlPlacement, error) {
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
		return placement, nil
	}
	return initializeSystemdHostWithPayloadBrokerRuntimeAndIdentity(
		ctx, installationRecoverer, lifecycleRecoverer, attachmentRecoverer,
		runtimeReconciler, repository, place,
		identityReconciler.ReconcileForStartup, brokerRuntime.Start,
	)
}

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
	return initializeSystemdHostWithPayloadBrokerRuntime(
		ctx, installationRecoverer, lifecycleRecoverer, attachmentRecoverer,
		runtimeReconciler, repository, place, nil,
	)
}

func initializeSystemdHostWithPayloadBrokerRuntime(
	ctx context.Context,
	installationRecoverer Recoverer,
	lifecycleRecoverer LifecycleRecoverer,
	attachmentRecoverer RuntimeAttachmentRecoverer,
	runtimeReconciler interface{ Reconcile(context.Context) error },
	repository registry.Repository,
	place systemdHostPlacementFunc,
	startBrokerRuntime func(context.Context) error,
) (*discovery.Service, containmentlinux.SystemdHostControlPlacement, error) {
	return initializeSystemdHostWithPayloadBrokerRuntimeAndIdentity(
		ctx, installationRecoverer, lifecycleRecoverer, attachmentRecoverer,
		runtimeReconciler, repository, place, nil, startBrokerRuntime,
	)
}

func initializeSystemdHostWithPayloadBrokerRuntimeAndIdentity(
	ctx context.Context,
	installationRecoverer Recoverer,
	lifecycleRecoverer LifecycleRecoverer,
	attachmentRecoverer RuntimeAttachmentRecoverer,
	runtimeReconciler interface{ Reconcile(context.Context) error },
	repository registry.Repository,
	place systemdHostPlacementFunc,
	reconcileIdentities func(context.Context) error,
	startBrokerRuntime func(context.Context) error,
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
	if err := installationRecoverer.Recover(ctx); err != nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, fmt.Errorf("recover Plugin installations before enabling subsystem: %w", err)
	}
	if err := lifecycleRecoverer.Recover(ctx); err != nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, fmt.Errorf("recover Plugin lifecycle operations before enabling subsystem: %w", err)
	}
	if err := attachmentRecoverer.Reconcile(ctx); err != nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, fmt.Errorf("recover runtime attachments before enabling subsystem: %w", err)
	}
	if err := runtimeReconciler.Reconcile(ctx); err != nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, fmt.Errorf("reconcile Plugin runtimes before enabling subsystem: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, err
	}
	if reconcileIdentities != nil {
		if err := reconcileIdentities(ctx); err != nil {
			return nil, containmentlinux.SystemdHostControlPlacement{}, fmt.Errorf("reconcile Linux Plugin OS identities before publishing broker Host session: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, err
	}
	if startBrokerRuntime != nil {
		if err := startBrokerRuntime(ctx); err != nil {
			return nil, containmentlinux.SystemdHostControlPlacement{}, fmt.Errorf("publish fresh payload broker Host session before exposing Plugin subsystem: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, err
	}
	service, err := discovery.NewService(repository)
	if err != nil {
		return nil, containmentlinux.SystemdHostControlPlacement{}, fmt.Errorf("initialize Plugin discovery after complete Host and broker recovery: %w", err)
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
