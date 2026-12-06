package runtimeattachment

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var ErrAttachmentRecoveryRequired = errors.New("runtime attachment requires manual or supervisor recovery")

// AttachmentRecovery reconciles durable RELEASING records after a Host restart.
// It only finalizes a release when exact process absence and fresh, recursive
// containment emptiness are both independently verified.
type AttachmentRecovery struct {
	repository     Repository
	identity       ProcessIdentityPort
	containment    ContainmentEvidencePort
	bindingRevoker ContainmentBindingRevoker
	now            func() time.Time
}

func NewAttachmentRecovery(repository Repository, identity ProcessIdentityPort, containment ...ContainmentEvidencePort) (*AttachmentRecovery, error) {
	if repository == nil || identity == nil || len(containment) > 1 {
		return nil, ErrInvalidRecord
	}
	var evidence ContainmentEvidencePort
	if len(containment) == 1 {
		evidence = containment[0]
	}
	return &AttachmentRecovery{repository: repository, identity: identity, containment: evidence, now: time.Now}, nil
}

// SetContainmentBindingRevoker installs the platform binding revoker. It must
// be configured during Host composition before startup recovery begins.
func (r *AttachmentRecovery) SetContainmentBindingRevoker(revoker ContainmentBindingRevoker) error {
	if r == nil || revoker == nil {
		return ErrInvalidRecord
	}
	r.bindingRevoker = revoker
	return nil
}

// Reconcile inspects all active attachment records. RELEASING records are
// finalized only when the exact process generation is absent and both the
// runtime and payload containment boundaries report EMPTY. Missing evidence
// adapters and all ambiguous observations fail closed.
func (r *AttachmentRecovery) Reconcile(ctx context.Context) error {
	if r == nil || r.repository == nil || r.identity == nil || ctx == nil || r.now == nil {
		return ErrInvalidRecord
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	records, err := r.repository.ListActive(ctx, MaxActiveRecords)
	if err != nil {
		return fmt.Errorf("list active runtime attachments for recovery: %w", err)
	}
	var recoveryErrors []error
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(recoveryErrors, err)...)
		}
		if record.State != StateReleasing {
			continue
		}
		if err := record.Process.Validate(true); err != nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("%w: instance %s has no valid process identity: %v", ErrAttachmentRecoveryRequired, record.Identity.InstanceID, err))
			continue
		}
		presence, err := r.identity.Verify(ctx, record.Process)
		if err != nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("verify process identity for instance %s: %w", record.Identity.InstanceID, err))
			continue
		}
		if presence != ProcessAbsent {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("%w: recorded process for instance %s is %s; exact process absence is required", ErrAttachmentRecoveryRequired, record.Identity.InstanceID, presence))
			continue
		}
		if r.containment == nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("%w: instance %s has no containment evidence adapter", ErrAttachmentRecoveryRequired, record.Identity.InstanceID))
			continue
		}
		snapshot, err := r.containment.InspectContainment(ctx, record)
		if err != nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("inspect containment for instance %s: %w", record.Identity.InstanceID, err))
			continue
		}
		if err := RequireEmptyContainment(snapshot); err != nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("%w: instance %s: %v", ErrAttachmentRecoveryRequired, record.Identity.InstanceID, err))
			continue
		}
		if r.bindingRevoker != nil {
			if err := r.bindingRevoker.RevokeAfterContainmentEmpty(ctx, record); err != nil {
				recoveryErrors = append(recoveryErrors, fmt.Errorf("revoke containment binding for instance %s: %w", record.Identity.InstanceID, err))
				continue
			}
		}

		next := record
		next.State = StateReleased
		next.Revision++
		next.UpdatedAt = r.now().UTC()
		if next.UpdatedAt.Before(record.UpdatedAt) {
			next.UpdatedAt = record.UpdatedAt
		}
		if err := next.Validate(); err != nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("validate recovered attachment %s: %w", record.Identity.InstanceID, err))
			continue
		}
		if err := r.repository.CompareAndSwap(ctx, next, record.Revision); err != nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("persist recovered attachment %s: %w", record.Identity.InstanceID, err))
		}
	}
	return errors.Join(recoveryErrors...)
}
