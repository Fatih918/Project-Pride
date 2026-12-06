//go:build linux

package startup

import (
	"context"
	"errors"
	"fmt"

	containmentlinux "pride-plugin-module/host/containment/linux"
	"pride-plugin-module/discovery"
	"pride-plugin-module/registry"
)

var ErrSystemdHostPlacementRequired = errors.New("verified systemd Host placement is required before Plugin startup")

// InitializeSystemdHostWithRuntimeAttachmentRecovery is the Linux
// systemd-service startup entry point. It places the current Host process in
// host-control before any Plugin recovery/reconciliation or discovery service
// is initialized.
//
// The caller must already hold startup.RecoveryLock for the complete Plugin
// subsystem lifetime. The systemd unit setup must pre-create host-control.
// This function is systemd-service only; desktop mode must use a distinct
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
			return containmentlinux.PlaceCurrentHostInSystemdControl(ctx, reader, unitName)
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
	if !placement.PlacementVerified || placement.ActivationAuthorized ||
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
