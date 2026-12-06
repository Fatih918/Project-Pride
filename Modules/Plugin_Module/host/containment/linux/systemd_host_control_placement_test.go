//go:build linux

package linux

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type placementReader struct {
	unit SystemdUnitSnapshot
	err  error
}

func (r placementReader) ReadUnit(context.Context, string) (SystemdUnitSnapshot, error) {
	return r.unit, r.err
}

type placementBackend struct {
	calls   int
	already bool
	err     error
	onPlace func(bool)
}

func (b *placementBackend) Place(_, _ string, _ int, already bool) error {
	b.calls++
	b.already = already
	if b.onPlace != nil {
		b.onPlace(already)
	}
	return b.err
}

func placementUnit() SystemdUnitSnapshot {
	return SystemdUnitSnapshot{
		Name: "pride-host.service", ControlGroup: "/system.slice/pride-host.service",
		ActiveState: "active", Delegate: true,
		DelegateControllers: []string{"cpu", "memory", "pids", "io"},
	}
}

func placementFiles(current string) hostControlReadFile {
	return func(name string) ([]byte, error) {
		switch name {
		case "/proc/self/mountinfo":
			return []byte("29 23 0:26 / /sys/fs/cgroup rw - cgroup2 cgroup rw\n"), nil
		case "/proc/self/cgroup":
			return []byte("0::" + current + "\n"), nil
		default:
			return nil, errors.New("unexpected proc path")
		}
	}
}

func TestPlaceCurrentHostInSystemdControlMovesAndVerifies(t *testing.T) {
	backend := &placementBackend{}
	current := "/system.slice/pride-host.service"
	backend.onPlace = func(already bool) {
		if !already {
			current = "/system.slice/pride-host.service/host-control"
		}
	}
	readFile := func(name string) ([]byte, error) {
		if name == "/proc/self/mountinfo" {
			return []byte("29 23 0:26 / /sys/fs/cgroup rw - cgroup2 cgroup rw\n"), nil
		}
		if name == "/proc/self/cgroup" {
			return []byte("0::" + current + "\n"), nil
		}
		return nil, errors.New("unexpected proc path")
	}
	result, err := placeCurrentHostInSystemdControl(context.Background(), placementReader{unit: placementUnit()}, "pride-host.service", 1234, readFile, backend)
	if err != nil {
		t.Fatal(err)
	}
	if backend.calls != 1 || backend.already || !result.PlacementVerified || result.ActivationAuthorized || result.AlreadyPlaced {
		t.Fatalf("unexpected placement result: backend=%+v result=%+v", backend, result)
	}
}

func TestPlaceCurrentHostInSystemdControlIsIdempotent(t *testing.T) {
	backend := &placementBackend{}
	result, err := placeCurrentHostInSystemdControl(context.Background(), placementReader{unit: placementUnit()}, "pride-host.service", 1234, placementFiles("/system.slice/pride-host.service/host-control"), backend)
	if err != nil {
		t.Fatal(err)
	}
	if !backend.already || !result.AlreadyPlaced {
		t.Fatalf("expected idempotent placement: backend=%+v result=%+v", backend, result)
	}
}

func TestPlaceCurrentHostInSystemdControlRejectsUntrustedUnitState(t *testing.T) {
	unit := placementUnit()
	unit.Delegate = false
	backend := &placementBackend{}
	_, err := placeCurrentHostInSystemdControl(context.Background(), placementReader{unit: unit}, unit.Name, 1234, placementFiles("/system.slice/pride-host.service"), backend)
	if !errors.Is(err, ErrSystemdHostControlPlacement) || backend.calls != 0 {
		t.Fatalf("expected fail-closed rejection, err=%v calls=%d", err, backend.calls)
	}
}

func TestPlaceCurrentHostInSystemdControlRejectsMissingController(t *testing.T) {
	unit := placementUnit()
	unit.DelegateControllers = []string{"cpu", "memory", "pids"}
	backend := &placementBackend{}
	_, err := placeCurrentHostInSystemdControl(context.Background(), placementReader{unit: unit}, unit.Name, 1234, placementFiles("/system.slice/pride-host.service"), backend)
	if !errors.Is(err, ErrSystemdHostControlPlacement) || backend.calls != 0 {
		t.Fatalf("expected missing-controller rejection, err=%v calls=%d", err, backend.calls)
	}
}

func TestPlaceCurrentHostInSystemdControlRejectsUnexpectedStartingCgroup(t *testing.T) {
	backend := &placementBackend{}
	_, err := placeCurrentHostInSystemdControl(context.Background(), placementReader{unit: placementUnit()}, "pride-host.service", 1234, placementFiles("/user.slice/user-1000.slice"), backend)
	if !errors.Is(err, ErrSystemdHostControlPlacement) || backend.calls != 0 {
		t.Fatalf("expected unexpected-cgroup rejection, err=%v calls=%d", err, backend.calls)
	}
}

func TestPlaceCurrentHostInSystemdControlRejectsPostMoveMismatch(t *testing.T) {
	backend := &placementBackend{}
	reads := 0
	readFile := func(name string) ([]byte, error) {
		if name == "/proc/self/mountinfo" {
			return []byte("29 23 0:26 / /sys/fs/cgroup rw - cgroup2 cgroup rw\n"), nil
		}
		if name == "/proc/self/cgroup" {
			reads++
			if reads == 1 {
				return []byte("0::/system.slice/pride-host.service\n"), nil
			}
			return []byte("0::/system.slice/pride-host.service\n"), nil
		}
		return nil, errors.New("unexpected proc path")
	}
	_, err := placeCurrentHostInSystemdControl(context.Background(), placementReader{unit: placementUnit()}, "pride-host.service", 1234, readFile, backend)
	if !errors.Is(err, ErrSystemdHostControlPlacement) || !strings.Contains(err.Error(), "kernel membership") {
		t.Fatalf("expected post-move verification failure, got %v", err)
	}
}

func TestPlaceCurrentHostInSystemdControlHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	backend := &placementBackend{}
	_, err := placeCurrentHostInSystemdControl(ctx, placementReader{unit: placementUnit()}, "pride-host.service", 1234, placementFiles("/system.slice/pride-host.service"), backend)
	if !errors.Is(err, context.Canceled) || backend.calls != 0 {
		t.Fatalf("expected cancellation before mutation, err=%v calls=%d", err, backend.calls)
	}
}

func TestParseCgroupProcessesRejectsDuplicateAndInvalidPID(t *testing.T) {
	for _, input := range []string{"1234\n1234\n", "0\n", "abc\n"} {
		if _, err := parseCgroupProcesses(input); err == nil {
			t.Fatalf("expected invalid PID list rejection for %q", input)
		}
	}
}
