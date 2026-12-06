//go:build linux

package linux

import (
	"context"
	"errors"
	"io/fs"\n\t"time"

	"pride-plugin-module/host/runtimeattachment"
)

var ErrContainmentLayoutUnavailable = errors.New("runtime cgroup layout is unavailable")

// CgroupLayoutResolver resolves a durable attachment to its supervisor-owned
// cgroup layout. Implementations must use trusted Host state, not caller paths.
type CgroupLayoutResolver interface {
	ResolveCgroupV2Layout(context.Context, runtimeattachment.Record) (CgroupV2Layout, error)
}

// LinuxContainmentEvidenceAdapter translates read-only cgroup v2 observations
// into the platform-neutral cleanup evidence contract.
type LinuxContainmentEvidenceAdapter struct {
	filesystem fs.FS
	resolver   CgroupLayoutResolver
}

func NewLinuxContainmentEvidenceAdapter(filesystem fs.FS, resolver CgroupLayoutResolver) (*LinuxContainmentEvidenceAdapter, error) {
	if filesystem == nil || resolver == nil {
		return nil, ErrContainmentLayoutUnavailable
	}
	return &LinuxContainmentEvidenceAdapter{filesystem: filesystem, resolver: resolver}, nil
}

func (a *LinuxContainmentEvidenceAdapter) InspectContainment(
	ctx context.Context,
	record runtimeattachment.Record,
) (runtimeattachment.ContainmentSnapshot, error) {
	if a == nil || a.filesystem == nil || a.resolver == nil || ctx == nil {
		return runtimeattachment.ContainmentSnapshot{}, ErrContainmentLayoutUnavailable
	}
	if err := record.Validate(); err != nil {
		return runtimeattachment.ContainmentSnapshot{}, err
	}
	layout, err := a.resolver.ResolveCgroupV2Layout(ctx, record)
	if err != nil {
		return runtimeattachment.ContainmentSnapshot{}, err
	}
	inspection, err := InspectCgroupV2Layout(ctx, a.filesystem, layout)
	if err != nil {
		return runtimeattachment.ContainmentSnapshot{}, err
	}
	emptiness, err := EvaluateCgroupV2Emptiness(inspection)
	if err != nil {
		return runtimeattachment.ContainmentSnapshot{}, err
	}
	return runtimeattachment.ContainmentSnapshot{
		RuntimeBoundary: mapContainmentEvidence(emptiness.RuntimeBoundary),
		PayloadBoundary: mapContainmentEvidence(emptiness.PayloadBoundary),
		ObservedAt:      time.Now().UTC(),
	}, nil
}

func mapContainmentEvidence(evidence Evidence) runtimeattachment.ContainmentEvidenceState {
	switch evidence.State {
	case EvidenceAvailable:
		return runtimeattachment.ContainmentEmpty
	case EvidenceUnavailable:
		return runtimeattachment.ContainmentPopulated
	default:
		return runtimeattachment.ContainmentUnknown
	}
}
