package startup

import (
	"context"
	"fmt"

	"pride-plugin-module/discovery"
	"pride-plugin-module/registry"
)

// RuntimeAttachmentRecoverer reconciles host-owned process attachment records
// before runtime observation and discovery become available.
type RuntimeAttachmentRecoverer interface {
	Reconcile(context.Context) error
}

// InitializeWithRuntimeAttachmentRecovery orders startup recovery so interrupted
// releases are reconciled before runtime observation. Discovery is exposed only
// after installation, lifecycle journal, attachment, and runtime recovery all
// succeed. The caller must hold the cross-process startup lock throughout.
func InitializeWithRuntimeAttachmentRecovery(
	ctx context.Context,
	installationRecoverer Recoverer,
	lifecycleRecoverer LifecycleRecoverer,
	attachmentRecoverer RuntimeAttachmentRecoverer,
	runtimeReconciler interface{ Reconcile(context.Context) error },
	repository registry.Repository,
) (*discovery.Service, error) {
	if installationRecoverer == nil || lifecycleRecoverer == nil ||
		attachmentRecoverer == nil || runtimeReconciler == nil || repository == nil {
		return nil, ErrMissingDependency
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := installationRecoverer.Recover(ctx); err != nil {
		return nil, fmt.Errorf("recover Plugin installations before enabling subsystem: %w", err)
	}
	if err := lifecycleRecoverer.Recover(ctx); err != nil {
		return nil, fmt.Errorf("recover Plugin lifecycle operations before enabling subsystem: %w", err)
	}
	if err := attachmentRecoverer.Reconcile(ctx); err != nil {
		return nil, fmt.Errorf("recover runtime attachments before enabling subsystem: %w", err)
	}
	if err := runtimeReconciler.Reconcile(ctx); err != nil {
		return nil, fmt.Errorf("reconcile Plugin runtimes before enabling subsystem: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	service, err := discovery.NewService(repository)
	if err != nil {
		return nil, fmt.Errorf("initialize Plugin discovery after complete recovery: %w", err)
	}
	return service, nil
}
