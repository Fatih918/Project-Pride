//go:build linux

package linux

import (
	"context"
	"errors"
	"testing"
)

type controllerEnablementBackend struct {
	enabled []string
	changed bool
	err     error
	calls   int
}

func (b *controllerEnablementBackend) Enable(_, _ string, _ int) ([]string, bool, error) {
	b.calls++
	return append([]string(nil), b.enabled...), b.changed, b.err
}

func TestEnableSystemdDelegatedControllersRequiresHostPlacement(t *testing.T) {
	backend := &controllerEnablementBackend{enabled: append([]string(nil), requiredControllers...)}
	readFile := placementFiles("/system.slice/pride-host.service/host-control")
	result, err := enableSystemdDelegatedControllers(
		context.Background(), placementReader{unit: placementUnit()},
		"pride-host.service", 1234, readFile, backend,
	)
	if err != nil {
		t.Fatal(err)
	}
	if backend.calls != 1 || !result.Verified || result.ActivationAuthorized ||
		!sameControllerSet(result.EnabledControllers, requiredControllers) {
		t.Fatalf("unexpected controller enablement: backend=%+v result=%+v", backend, result)
	}
}

func TestEnableSystemdDelegatedControllersRejectsMissingDelegationBeforeMutation(t *testing.T) {
	unit := placementUnit()
	unit.DelegateControllers = []string{"cpu", "memory", "pids"}
	backend := &controllerEnablementBackend{enabled: append([]string(nil), requiredControllers...)}
	_, err := enableSystemdDelegatedControllers(
		context.Background(), placementReader{unit: unit}, unit.Name, 1234,
		placementFiles("/system.slice/pride-host.service/host-control"), backend,
	)
	if !errors.Is(err, ErrSystemdControllerEnablement) || backend.calls != 0 {
		t.Fatalf("expected delegation rejection before backend call, err=%v calls=%d", err, backend.calls)
	}
}

func TestEnableSystemdDelegatedControllersRejectsHostOutsideHostControl(t *testing.T) {
	backend := &controllerEnablementBackend{enabled: append([]string(nil), requiredControllers...)}
	readFile := func(name string) ([]byte, error) {
		if name == "/proc/self/cgroup" {
			return []byte("0::/system.slice/other.service\n"), nil
		}
		return placementFiles("/system.slice/pride-host.service/host-control")(name)
	}
	_, err := enableSystemdDelegatedControllers(
		context.Background(), placementReader{unit: placementUnit()},
		"pride-host.service", 1234, readFile, backend,
	)
	if !errors.Is(err, ErrSystemdControllerEnablement) || backend.calls != 0 {
		t.Fatalf("expected placement rejection before backend call, err=%v calls=%d", err, backend.calls)
	}
}

func TestEnableSystemdDelegatedControllersRejectsIncompleteBackendEvidence(t *testing.T) {
	backend := &controllerEnablementBackend{enabled: []string{"cpu", "memory", "pids"}}
	_, err := enableSystemdDelegatedControllers(
		context.Background(), placementReader{unit: placementUnit()},
		"pride-host.service", 1234, placementFiles("/system.slice/pride-host.service/host-control"), backend,
	)
	if !errors.Is(err, ErrSystemdControllerEnablement) {
		t.Fatalf("expected incomplete controller evidence rejection, got %v", err)
	}
}

func TestEnableSystemdDelegatedControllersRevalidatesManagerIdentity(t *testing.T) {
	reader := &changingPlacementReader{
		first: placementUnit(),
		second: func() SystemdUnitSnapshot {
			unit := placementUnit()
			unit.ControlGroup = "/system.slice/replaced.service"
			return unit
		}(),
	}
	backend := &controllerEnablementBackend{enabled: append([]string(nil), requiredControllers...)}
	_, err := enableSystemdDelegatedControllers(
		context.Background(), reader, "pride-host.service", 1234,
		placementFiles("/system.slice/pride-host.service/host-control"), backend,
	)
	if !errors.Is(err, ErrSystemdControllerEnablement) || backend.calls != 1 {
		t.Fatalf("expected manager identity revalidation failure, err=%v calls=%d", err, backend.calls)
	}
}

func TestEnableSystemdDelegatedControllersHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	backend := &controllerEnablementBackend{enabled: append([]string(nil), requiredControllers...)}
	_, err := enableSystemdDelegatedControllers(
		ctx, placementReader{unit: placementUnit()}, "pride-host.service", 1234,
		placementFiles("/system.slice/pride-host.service/host-control"), backend,
	)
	if !errors.Is(err, context.Canceled) || backend.calls != 0 {
		t.Fatalf("expected cancellation before mutation, err=%v calls=%d", err, backend.calls)
	}
}

func TestParseControllerSetRejectsMalformedAndDuplicateEntries(t *testing.T) {
	for _, input := range []string{"cpu cpu", "+cpu", "cpu\n../../memory", "cpu,io"} {
		if _, err := parseControllerSet(input, false); err == nil {
			t.Errorf("parseControllerSet(%q) unexpectedly succeeded", input)
		}
	}
	parsed, err := parseControllerSet("+cpu memory pids io", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range requiredControllers {
		if _, ok := parsed[name]; !ok {
			t.Errorf("controller %q missing from parsed set", name)
		}
	}
}
