//go:build linux

package linux

import (
	"context"
	"errors"
	"testing"
	"testing/fstest"
)

func systemdPreflightFS(serviceProcesses, hostProcesses, controllers string) fstest.MapFS {
	return fstest.MapFS{
		"system.slice/pride-host.service/cgroup.type":               {Data: []byte("domain\n")},
		"system.slice/pride-host.service/cgroup.procs":              {Data: []byte(serviceProcesses)},
		"system.slice/pride-host.service/cgroup.subtree_control":    {Data: []byte(controllers)},
		"system.slice/pride-host.service/host-control/cgroup.type":  {Data: []byte("domain\n")},
		"system.slice/pride-host.service/host-control/cgroup.procs": {Data: []byte(hostProcesses)},
	}
}

func validSystemdProvisioningUnit() SystemdUnitSnapshot {
	return SystemdUnitSnapshot{
		Name: "pride-host.service", ControlGroup: "/system.slice/pride-host.service",
		ActiveState: "active", Delegate: true,
		DelegateControllers: []string{"cpu", "memory", "pids", "io"},
	}
}

func TestInspectSystemdProvisioningRootRequiresHostMovedOutOfServiceRoot(t *testing.T) {
	filesystem := systemdPreflightFS("", "1234\n", "cpu memory pids io")
	root, err := InspectSystemdProvisioningRoot(context.Background(), filesystem, validSystemdProvisioningUnit(), 1234)
	if err != nil {
		t.Fatal(err)
	}
	if root.ServiceRoot != "system.slice/pride-host.service" ||
		root.HostControl != "system.slice/pride-host.service/host-control" ||
		!root.PreflightOnly || root.ActivationAuthorized {
		t.Fatalf("unexpected preflight result: %#v", root)
	}
}

func TestInspectSystemdProvisioningRootRejectsProcessesInServiceRoot(t *testing.T) {
	filesystem := systemdPreflightFS("1234\n", "1234\n", "cpu memory pids io")
	_, err := InspectSystemdProvisioningRoot(context.Background(), filesystem, validSystemdProvisioningUnit(), 1234)
	if !errors.Is(err, ErrSystemdProvisioningPreflight) {
		t.Fatalf("got %v", err)
	}
}

func TestInspectSystemdProvisioningRootRequiresHostPIDInHostControl(t *testing.T) {
	filesystem := systemdPreflightFS("", "4321\n", "cpu memory pids io")
	_, err := InspectSystemdProvisioningRoot(context.Background(), filesystem, validSystemdProvisioningUnit(), 1234)
	if !errors.Is(err, ErrSystemdProvisioningPreflight) {
		t.Fatalf("got %v", err)
	}
}

func TestInspectSystemdProvisioningRootRequiresDelegatedAndEnabledControllers(t *testing.T) {
	unit := validSystemdProvisioningUnit()
	unit.DelegateControllers = []string{"cpu", "memory", "pids"}
	filesystem := systemdPreflightFS("", "1234\n", "cpu memory pids io")
	_, err := InspectSystemdProvisioningRoot(context.Background(), filesystem, unit, 1234)
	if !errors.Is(err, ErrSystemdProvisioningPreflight) {
		t.Fatalf("missing delegation: %v", err)
	}

	unit = validSystemdProvisioningUnit()
	filesystem = systemdPreflightFS("", "1234\n", "cpu memory pids")
	_, err = InspectSystemdProvisioningRoot(context.Background(), filesystem, unit, 1234)
	if !errors.Is(err, ErrSystemdProvisioningPreflight) {
		t.Fatalf("missing enabled controller: %v", err)
	}
}

func TestInspectSystemdProvisioningRootRejectsInvalidUnitAndCancellation(t *testing.T) {
	unit := validSystemdProvisioningUnit()
	unit.ActiveState = "inactive"
	filesystem := systemdPreflightFS("", "1234\n", "cpu memory pids io")
	_, err := InspectSystemdProvisioningRoot(context.Background(), filesystem, unit, 1234)
	if !errors.Is(err, ErrSystemdProvisioningPreflight) {
		t.Fatalf("got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = InspectSystemdProvisioningRoot(ctx, filesystem, validSystemdProvisioningUnit(), 1234)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestInspectSystemdProvisioningRootRejectsMissingHostControl(t *testing.T) {
	filesystem := fstest.MapFS{
		"system.slice/pride-host.service/cgroup.type":            {Data: []byte("domain\n")},
		"system.slice/pride-host.service/cgroup.procs":           {Data: []byte("")},
		"system.slice/pride-host.service/cgroup.subtree_control": {Data: []byte("cpu memory pids io")},
	}
	_, err := InspectSystemdProvisioningRoot(context.Background(), filesystem, validSystemdProvisioningUnit(), 1234)
	if !errors.Is(err, ErrSystemdProvisioningPreflight) {
		t.Fatalf("got %v", err)
	}
}
