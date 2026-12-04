package runtimeattachment

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var ErrAttachmentRecoveryRequired = errors.New("runtime attachment requires manual or supervisor recovery")

// AttachmentRecovery reconciles durable RELEASING records after a Host restart.
// It only finalizes a release when the platform identity port proves that the
// exact recorded process generation is absent. A present or ambiguous process
// is never terminated by PID and remains durably RELEASING.
type AttachmentRecovery struct {
	repository Repository
	identity   ProcessIdentityPort
	now        func() time.Time
}

func NewAttachmentRecovery(repository Repository, identity ProcessIdentityPort) (*AttachmentRecovery, error) {
	if repository == nil || identity == nil {
		return nil, ErrInvalidRecord
	}
	return &AttachmentRecovery{repository: repository, identity: identity, now: time.Now}, nil
}

// Reconcile inspects all active attachment records. RELEASING records are
// finalized only after exact process absence is verified. Other active states,
// a present process, and unknown process identity fail closed.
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
			recoveryErrors = append(recoveryErrors, fmt.Errorf("%w: instance %s is %s", ErrAttachmentRecoveryRequired, record.Identity.InstanceID, record.State))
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
		switch presence {
		case ProcessAbsent:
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
		case ProcessPresent:
			recoveryErrors = append(recoveryErrors, fmt.Errorf("%w: recorded process for instance %s is still present; supervisor reattachment is required", ErrAttachmentRecoveryRequired, record.Identity.InstanceID))
		case ProcessUnknown:
			recoveryErrors = append(recoveryErrors, fmt.Errorf("%w: process identity for instance %s is ambiguous", ErrAttachmentRecoveryRequired, record.Identity.InstanceID))
		default:
			recoveryErrors = append(recoveryErrors, fmt.Errorf("%w: process identity port returned invalid presence %q for instance %s", ErrAttachmentRecoveryRequired, presence, record.Identity.InstanceID))
		}
	}
	return errors.Join(recoveryErrors...)
}
