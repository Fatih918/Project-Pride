//go:build linux

package composition

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	linuxcontainment "pride-plugin-module/host/containment/linux"
	"pride-plugin-module/host/runtimeattachment"
)

var ErrLinuxProcessVerification = errors.New("Linux cgroup process verification failed")

// LinuxCgroupProcessVerification is a read-only, point-in-time correlation of
// a durable Host-owned process locator with direct payload-cgroup membership.
// Verified means the expected PID was observed in the payload cgroup both
// before and after ProcessIdentityPort.Verify returned ProcessPresent. It is
// deliberately not an activation authorization or an atomic placement proof.
type LinuxCgroupProcessVerification struct {
	BeforeMembership         linuxcontainment.Evidence
	ProcessPresence          runtimeattachment.ProcessPresence
	AfterMembership          linuxcontainment.Evidence
	IdentityAndMembershipOK  bool
	ReadOnly                 bool
	ActivationAuthorized     bool
}

// LinuxCgroupProcessVerifier correlates cgroup.procs snapshots with the exact
// process generation, OS identity, and executable identity in a durable
// runtime attachment. It never accepts an arbitrary PID as its trust source.
type LinuxCgroupProcessVerifier struct {
	filesystem fs.FS
	layout     linuxcontainment.CgroupV2Layout
	identity   runtimeattachment.ProcessIdentityPort
}

func NewLinuxCgroupProcessVerifier(
	filesystem fs.FS,
	layout linuxcontainment.CgroupV2Layout,
	identity runtimeattachment.ProcessIdentityPort,
) (*LinuxCgroupProcessVerifier, error) {
	if filesystem == nil || identity == nil {
		return nil, runtimeattachment.ErrInvalidRecord
	}
	if err := linuxcontainment.ValidateCgroupV2Layout(layout); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrLinuxProcessVerification, err)
	}
	return &LinuxCgroupProcessVerifier{
		filesystem: filesystem,
		layout:     layout,
		identity:   identity,
	}, nil
}

// VerifyPayloadProcess requires a valid Linux attachment in an active
// process-bearing state. It first requires the recorded PID to appear in the
// payload cgroup, verifies the complete durable ProcessLocator, then takes a
// second cgroup snapshot and requires the same PID to remain directly listed.
//
// The two cgroup reads and process verification are not atomic. A process can
// theoretically move away and back between observations; callers must treat
// this as bounded evidence only, never as stable placement or activation proof.
// A missing PID is a membership mismatch, not proof that the process is absent.
func (v *LinuxCgroupProcessVerifier) VerifyPayloadProcess(
	ctx context.Context,
	record runtimeattachment.Record,
) (LinuxCgroupProcessVerification, error) {
	result := LinuxCgroupProcessVerification{
		ProcessPresence:      runtimeattachment.ProcessUnknown,
		ReadOnly:             true,
		ActivationAuthorized: false,
	}
	if v == nil || v.filesystem == nil || v.identity == nil || ctx == nil {
		return result, runtimeattachment.ErrInvalidRecord
	}
	if record.Validate() != nil || record.Platform != "linux" ||
		(record.State != runtimeattachment.StateSpawned &&
			record.State != runtimeattachment.StateAuthenticated &&
			record.State != runtimeattachment.StateReleasing) {
		return result, runtimeattachment.ErrInvalidRecord
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}

	before, err := linuxcontainment.InspectCgroupV2Layout(ctx, v.filesystem, v.layout)
	if err != nil {
		return result, fmt.Errorf("%w: inspect payload cgroup before identity verification: %v", ErrLinuxProcessVerification, err)
	}
	result.BeforeMembership = linuxPayloadMembership(before, uint32(record.Process.PID))
	if result.BeforeMembership.State != linuxcontainment.EvidenceAvailable {
		return result, nil
	}

	if err := ctx.Err(); err != nil {
		return result, err
	}
	presence, err := v.identity.Verify(ctx, record.Process)
	if err != nil {
		return result, fmt.Errorf("%w: verify durable process identity: %v", ErrLinuxProcessVerification, err)
	}
	switch presence {
	case runtimeattachment.ProcessPresent, runtimeattachment.ProcessAbsent, runtimeattachment.ProcessUnknown:
		result.ProcessPresence = presence
	default:
		return result, fmt.Errorf("%w: process identity port returned invalid presence %q", ErrLinuxProcessVerification, presence)
	}
	if presence != runtimeattachment.ProcessPresent {
		return result, nil
	}

	if err := ctx.Err(); err != nil {
		return result, err
	}
	after, err := linuxcontainment.InspectCgroupV2Layout(ctx, v.filesystem, v.layout)
	if err != nil {
		return result, fmt.Errorf("%w: inspect payload cgroup after identity verification: %v", ErrLinuxProcessVerification, err)
	}
	result.AfterMembership = linuxPayloadMembership(after, uint32(record.Process.PID))
	result.IdentityAndMembershipOK = result.AfterMembership.State == linuxcontainment.EvidenceAvailable
	return result, nil
}

func linuxPayloadMembership(
	inspection linuxcontainment.CgroupV2LayoutInspection,
	expectedPID uint32,
) linuxcontainment.Evidence {
	payload, ok := inspection.Nodes["payload"]
	if !ok {
		return linuxcontainment.Evidence{
			State:  linuxcontainment.EvidenceUnknown,
			Detail: "payload cgroup observation is missing",
		}
	}
	if payload.Processes.State != linuxcontainment.EvidenceAvailable {
		return linuxcontainment.Evidence{
			State:  payload.Processes.State,
			Detail: "payload cgroup process membership is not available: " + payload.Processes.Detail,
		}
	}
	for _, pid := range payload.ProcessIDs {
		if pid == expectedPID {
			return linuxcontainment.Evidence{
				State:  linuxcontainment.EvidenceAvailable,
				Detail: "expected attachment PID is directly listed in payload cgroup snapshot",
			}
		}
	}
	return linuxcontainment.Evidence{
		State:  linuxcontainment.EvidenceUnavailable,
		Detail: "expected attachment PID is not directly listed in payload cgroup snapshot",
	}
}
