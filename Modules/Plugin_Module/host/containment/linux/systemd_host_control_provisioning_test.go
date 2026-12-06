//go:build linux

package linux

import (
	"context"
	"errors"
	"testing"
)

type preparationBackend struct {
	created bool
	err     error
	calls   int
}

func (b *preparationBackend) Prepare(_ string, _ int) (bool, error) {
	b.calls++
	return b.created, b.err
}

func TestPrepareSystemdHostControlVerifiesManagerAndDelegation(t *testing.T) {
	backend := &preparationBackend{created: true}
	result, err := prepareSystemdHostControl(
		context.Background(), placementReader{unit: placementUnit()},
		"pride-host.service", 1234, placementFiles("/system.slice/pride-host.service"), backend,
	)
	if err != nil {
		t.Fatal(err)
	}
	if backend.calls != 1 || !result.Created || !result.Verified || result.ActivationAuthorized {
		t.Fatalf("unexpected preparation result: backend=%+v result=%+v", backend, result)
	}
	if result.HostControl != "/sys/fs/cgroup/system.slice/pride-host.service/host-control" {
		t.Fatalf("host-control path = %q", result.HostControl)
	}
}

func TestPrepareSystemdHostControlRejectsMissingDelegationBeforeMutation(t *testing.T) {
	unit := placementUnit()
	unit.DelegateControllers = []string{"cpu", "memory", "pids"}
	backend := &preparationBackend{}
	_, err := prepareSystemdHostControl(
		context.Background(), placementReader{unit: unit},
		unit.Name, 1234, placementFiles("/system.slice/pride-host.service"), backend,
	)
	if !errors.Is(err, ErrSystemdHostControlPreparation) || backend.calls != 0 {
		t.Fatalf("expected fail-closed delegation check, err=%v calls=%d", err, backend.calls)
	}
}

func TestPrepareSystemdHostControlRejectsManagerIdentityChange(t *testing.T) {
	reader := changingPlacementReader{first: placementUnit(), second: func() SystemdUnitSnapshot {
		unit := placementUnit()
		unit.ControlGroup = "/system.slice/replaced.service"
		return unit
	}()}
	backend := &preparationBackend{}
	_, err := prepareSystemdHostControl(
		context.Background(), &reader, "pride-host.service", 1234,
		placementFiles("/system.slice/pride-host.service"), backend,
	)
	if !errors.Is(err, ErrSystemdHostControlPreparation) || backend.calls != 1 {
		t.Fatalf("expected manager revalidation failure, err=%v calls=%d", err, backend.calls)
	}
}

func TestPrepareSystemdHostControlHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	backend := &preparationBackend{}
	_, err := prepareSystemdHostControl(
		ctx, placementReader{unit: placementUnit()}, "pride-host.service",
		1234, placementFiles("/system.slice/pride-host.service"), backend,
	)
	if !errors.Is(err, context.Canceled) || backend.calls != 0 {
		t.Fatalf("expected cancellation before mutation, err=%v calls=%d", err, backend.calls)
	}
}

type changingPlacementReader struct {
	first  SystemdUnitSnapshot
	second SystemdUnitSnapshot
	calls  int
}

func (r *changingPlacementReader) ReadUnit(context.Context, string) (SystemdUnitSnapshot, error) {
	r.calls++
	if r.calls == 1 {
		return r.first, nil
	}
	return r.second, nil
}
