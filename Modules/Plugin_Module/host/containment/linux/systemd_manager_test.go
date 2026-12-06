//go:build linux

package linux

import (
	"context"
	"errors"
	"testing"
)

type fakeSystemdUnitReader struct {
	snapshot SystemdUnitSnapshot
	err      error
}

func (reader fakeSystemdUnitReader) ReadUnit(_ context.Context, _ string) (SystemdUnitSnapshot, error) {
	return reader.snapshot, reader.err
}

func validSystemdSnapshot() SystemdUnitSnapshot {
	return SystemdUnitSnapshot{
		Name:                "pride-host.service",
		ControlGroup:        "/system.slice/pride-host.service",
		ActiveState:         "active",
		Delegate:            true,
		DelegateControllers: []string{"cpu", "memory", "pids", "io"},
	}
}

func validSystemdDiscovery() Report {
	report := completeSystemdDiscovery()
	report.CgroupPath = availableEvidence("/sys/fs/cgroup/system.slice/pride-host.service/host-control")
	return report
}

func TestCollectSystemdEvidenceMapsOnlyManagerVerifiedProperties(t *testing.T) {
	evidence, err := CollectSystemdEvidence(
		context.Background(),
		fakeSystemdUnitReader{snapshot: validSystemdSnapshot()},
		"pride-host.service",
		validSystemdDiscovery(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if evidence.UnitIdentity.State != EvidenceAvailable {
		t.Fatalf("unit identity = %+v", evidence.UnitIdentity)
	}
	if evidence.DelegateEnabled.State != EvidenceAvailable {
		t.Fatalf("delegate evidence = %+v", evidence.DelegateEnabled)
	}
	if evidence.DelegatedControllers.State != EvidenceAvailable {
		t.Fatalf("controller evidence = %+v", evidence.DelegatedControllers)
	}

	unknown := []struct {
		name string
		item Evidence
	}{
		{"outer boundary", evidence.OuterBoundaryOwnership},
		{"inner boundary", evidence.InnerBoundaryDelegation},
		{"pre-execution placement", evidence.PreExecutionPlacement},
		{"owner-death cleanup", evidence.OwnerDeathCleanup},
		{"payload isolation", evidence.PayloadControlIsolation},
		{"resource policy", evidence.ResourceAndAuthorityPolicy},
	}
	for _, item := range unknown {
		if item.item.State != EvidenceUnknown {
			t.Errorf("%s state = %q, want unknown", item.name, item.item.State)
		}
	}
}

func TestCollectSystemdEvidenceRejectsInactiveOrMismatchedUnit(t *testing.T) {
	tests := []struct {
		name     string
		snapshot SystemdUnitSnapshot
		want     EvidenceState
	}{
		{
			name: "inactive unit",
			snapshot: func() SystemdUnitSnapshot {
				snapshot := validSystemdSnapshot()
				snapshot.ActiveState = "inactive"
				return snapshot
			}(),
			want: EvidenceUnavailable,
		},
		{
			name:     "process outside unit",
			snapshot: validSystemdSnapshot(),
			want:     EvidenceUnavailable,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			discovery := validSystemdDiscovery()
			if test.name == "process outside unit" {
				discovery.CgroupPath = availableEvidence("/sys/fs/cgroup/user.slice/user-1000.slice/session.scope")
			}
			evidence, err := CollectSystemdEvidence(
				context.Background(),
				fakeSystemdUnitReader{snapshot: test.snapshot},
				"pride-host.service",
				discovery,
			)
			if err != nil {
				t.Fatal(err)
			}
			if evidence.UnitIdentity.State != test.want {
				t.Fatalf("unit identity state = %q, want %q", evidence.UnitIdentity.State, test.want)
			}
		})
	}
}

func TestCollectSystemdEvidenceBlocksMissingDelegation(t *testing.T) {
	snapshot := validSystemdSnapshot()
	snapshot.Delegate = false
	snapshot.DelegateControllers = []string{"cpu", "memory"}

	evidence, err := CollectSystemdEvidence(
		context.Background(),
		fakeSystemdUnitReader{snapshot: snapshot},
		"pride-host.service",
		validSystemdDiscovery(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if evidence.DelegateEnabled.State != EvidenceUnavailable {
		t.Fatalf("delegate state = %q", evidence.DelegateEnabled.State)
	}
	if evidence.DelegatedControllers.State != EvidenceUnavailable {
		t.Fatalf("controller state = %q", evidence.DelegatedControllers.State)
	}
	if evidence.OwnerDeathCleanup.State != EvidenceUnknown {
		t.Fatalf("owner-death cleanup = %q, want unknown", evidence.OwnerDeathCleanup.State)
	}
}

func TestCollectSystemdEvidenceRejectsMalformedManagerSnapshot(t *testing.T) {
	tests := []struct {
		name     string
		snapshot SystemdUnitSnapshot
	}{
		{
			name: "wrong unit",
			snapshot: func() SystemdUnitSnapshot {
				snapshot := validSystemdSnapshot()
				snapshot.Name = "other.service"
				return snapshot
			}(),
		},
		{
			name: "relative cgroup",
			snapshot: func() SystemdUnitSnapshot {
				snapshot := validSystemdSnapshot()
				snapshot.ControlGroup = "system.slice/pride-host.service"
				return snapshot
			}(),
		},
		{
			name: "unclean cgroup",
			snapshot: func() SystemdUnitSnapshot {
				snapshot := validSystemdSnapshot()
				snapshot.ControlGroup = "/system.slice/../other.service"
				return snapshot
			}(),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := CollectSystemdEvidence(
				context.Background(),
				fakeSystemdUnitReader{snapshot: test.snapshot},
				"pride-host.service",
				validSystemdDiscovery(),
			)
			if !errors.Is(err, ErrInvalidSystemdUnitSnapshot) {
				t.Fatalf("error = %v, want ErrInvalidSystemdUnitSnapshot", err)
			}
		})
	}
}

func TestCollectSystemdEvidencePropagatesReaderFailure(t *testing.T) {
	expected := errors.New("systemd manager unavailable")
	_, err := CollectSystemdEvidence(
		context.Background(),
		fakeSystemdUnitReader{err: expected},
		"pride-host.service",
		validSystemdDiscovery(),
	)
	if !errors.Is(err, expected) {
		t.Fatalf("error = %v, want wrapped manager error", err)
	}
}

func TestCollectSystemdEvidenceRejectsWrongDeploymentProfile(t *testing.T) {
	discovery := validSystemdDiscovery()
	discovery.DeploymentMode = DeploymentDesktop

	_, err := CollectSystemdEvidence(
		context.Background(),
		fakeSystemdUnitReader{snapshot: validSystemdSnapshot()},
		"pride-host.service",
		discovery,
	)
	if !errors.Is(err, ErrInvalidSystemdEvidence) {
		t.Fatalf("error = %v, want ErrInvalidSystemdEvidence", err)
	}
}

func TestCollectSystemdEvidenceHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := CollectSystemdEvidence(
		ctx,
		fakeSystemdUnitReader{snapshot: validSystemdSnapshot()},
		"pride-host.service",
		validSystemdDiscovery(),
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestCollectSystemdEvidenceAllowsInactiveUnitWithoutControlGroup(t *testing.T) {
	snapshot := validSystemdSnapshot()
	snapshot.ActiveState = "inactive"
	snapshot.ControlGroup = ""

	evidence, err := CollectSystemdEvidence(
		context.Background(),
		fakeSystemdUnitReader{snapshot: snapshot},
		"pride-host.service",
		validSystemdDiscovery(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if evidence.UnitIdentity.State != EvidenceUnavailable {
		t.Fatalf("unit identity = %q, want unavailable", evidence.UnitIdentity.State)
	}
}
