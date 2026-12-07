//go:build linux

package linux

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type payloadBrokerCgroupBackendStub struct {
	delegatedPath       string
	delegatedUID        uint32
	delegatedGID        uint32
	killedPath          string
	killedUID           uint32
	killedGID           uint32
	delegatedPayloadUID uint32
	payloadUID          uint32
	killTimeout         time.Duration
	delegateCalls       int
	killCalls           int
	delegateErr         error
	killErr             error
}

func (s *payloadBrokerCgroupBackendStub) DelegatePayload(_, relativePath string, uid, gid, payloadUID uint32) error {
	s.delegateCalls++
	s.delegatedPath, s.delegatedUID, s.delegatedGID = relativePath, uid, gid
	s.delegatedPayloadUID = payloadUID
	return s.delegateErr
}

func (s *payloadBrokerCgroupBackendStub) KillPayload(_ context.Context, _, relativePath string, uid, gid, payloadUID uint32, timeout time.Duration) error {
	s.killCalls++
	s.killedPath, s.killedUID, s.killedGID = relativePath, uid, gid
	s.payloadUID, s.killTimeout = payloadUID, timeout
	return s.killErr
}

func validSystemdPayloadBrokerRuntime() PayloadBrokerRuntime {
	return PayloadBrokerRuntime{
		InstanceID: "runtime-1", OperationID: "operation-1", HostSessionID: "host-session-1",
		Generation: 3, DeploymentMode: DeploymentSystemdService, ManagerUnit: "pride-host.service",
		BootstrapPath: "system.slice/pride-host.service/runtime-0123456789abcdef01234567/bootstrap",
		BootstrapUID:  1200, BootstrapGID: 1200, PayloadUID: 1201, PayloadGID: 1201,
	}
}

func validPayloadBrokerUnit() SystemdUnitSnapshot {
	return SystemdUnitSnapshot{
		Name: "pride-host.service", ControlGroup: "/system.slice/pride-host.service",
		ActiveState: "active", Delegate: true, DelegateControllers: append([]string(nil), requiredControllers...),
	}
}

func TestPayloadCgroupParentBoundaryRequiresHostOwnedNonWritableAnchor(t *testing.T) {
	directoryMode := uint32(unix.S_IFDIR | 0755)
	controlMode := uint32(unix.S_IFREG | 0644)
	targets := []payloadCgroupOwnerTarget{
		{uid: 1000, gid: 1000, mode: controlMode},
		{uid: 1000, gid: 1000, mode: controlMode},
		{uid: 1000, gid: 1000, mode: controlMode},
	}
	if !payloadCgroupParentBoundarySafe(1000, directoryMode, 1200, 1201, targets) {
		t.Fatal("safe Host-owned parent was rejected")
	}
	cases := []struct {
		name          string
		directoryUID  uint32
		directoryMode uint32
		targets       []payloadCgroupOwnerTarget
	}{
		{"Bootstrap owns parent directory", 1200, directoryMode, targets},
		{"payload owns parent directory", 1201, directoryMode, targets},
		{"parent directory is group writable", 1000, uint32(unix.S_IFDIR | 0775), targets},
		{"parent directory is not writable by owner", 1000, uint32(unix.S_IFDIR | 0555), targets},
		{"Bootstrap owns parent control", 1000, directoryMode, []payloadCgroupOwnerTarget{{uid: 1200, gid: 1000, mode: controlMode}}},
		{"payload owns parent control", 1000, directoryMode, []payloadCgroupOwnerTarget{{uid: 1201, gid: 1000, mode: controlMode}}},
		{"parent control is group writable", 1000, directoryMode, []payloadCgroupOwnerTarget{{uid: 1000, gid: 1000, mode: uint32(unix.S_IFREG | 0664)}}},
		{"parent control is not owner writable", 1000, directoryMode, []payloadCgroupOwnerTarget{{uid: 1000, gid: 1000, mode: uint32(unix.S_IFREG | 0444)}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if payloadCgroupParentBoundarySafe(tc.directoryUID, tc.directoryMode, 1200, 1201, tc.targets) {
				t.Fatal("unsafe parent boundary was accepted")
			}
		})
	}
}

func TestPayloadCgroupOwnershipStateRejectsPartialBootstrapOwnership(t *testing.T) {
	cases := []struct {
		name         string
		directoryUID uint32
		directoryGID uint32
		targets      []payloadCgroupOwnerTarget
		wantAll      bool
		wantNone     bool
	}{
		{
			name:         "fully delegated",
			directoryUID: 1200, directoryGID: 1200,
			targets: []payloadCgroupOwnerTarget{{uid: 1200, gid: 1200}, {uid: 1200, gid: 1200}},
			wantAll: true,
		},
		{
			name:         "not delegated",
			directoryUID: 1000, directoryGID: 1000,
			targets:      []payloadCgroupOwnerTarget{{uid: 1000, gid: 1000}, {uid: 1000, gid: 1000}},
			wantNone:     true,
		},
		{
			name:         "directory partially owned by bootstrap",
			directoryUID: 1200, directoryGID: 1000,
			targets:      []payloadCgroupOwnerTarget{{uid: 1000, gid: 1000}, {uid: 1000, gid: 1000}},
		},
		{
			name:         "control partially owned by bootstrap",
			directoryUID: 1000, directoryGID: 1000,
			targets:      []payloadCgroupOwnerTarget{{uid: 1200, gid: 1000}, {uid: 1000, gid: 1000}},
		},
		{
			name:         "matching group without bootstrap ownership",
			directoryUID: 1000, directoryGID: 1200,
			targets:      []payloadCgroupOwnerTarget{{uid: 1000, gid: 1200}, {uid: 1000, gid: 1000}},
			wantNone:     true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotAll, gotNone := payloadCgroupOwnershipState(tc.directoryUID, tc.directoryGID, 1200, 1200, tc.targets)
			if gotAll != tc.wantAll || gotNone != tc.wantNone {
				t.Fatalf("ownership state = all:%t none:%t, want all:%t none:%t", gotAll, gotNone, tc.wantAll, tc.wantNone)
			}
		})
	}
}

func TestSystemdPayloadBrokerOperationsDelegatesExactPayloadSubtree(t *testing.T) {
	backend := &payloadBrokerCgroupBackendStub{}
	operations := &SystemdPayloadBrokerOperations{
		reader:     payloadBrokerSystemdReaderStub{snapshot: validPayloadBrokerUnit()},
		cgroupRoot: "/sys/fs/cgroup", backend: backend,
	}
	runtime := validSystemdPayloadBrokerRuntime()
	if err := operations.CreatePayload(context.Background(), runtime); err != nil {
		t.Fatal(err)
	}
	if backend.delegateCalls != 1 || backend.delegatedUID != runtime.BootstrapUID ||
		backend.delegatedGID != runtime.BootstrapGID || backend.delegatedPayloadUID != runtime.PayloadUID ||
		backend.delegatedPath != "system.slice/pride-host.service/runtime-0123456789abcdef01234567/payload-delegation/payload" {
		t.Fatalf("unexpected delegation request: %+v", backend)
	}
}

func TestSystemdPayloadBrokerOperationsKillsExactPayloadSubtree(t *testing.T) {
	backend := &payloadBrokerCgroupBackendStub{}
	operations := &SystemdPayloadBrokerOperations{
		reader:     payloadBrokerSystemdReaderStub{snapshot: validPayloadBrokerUnit()},
		cgroupRoot: "/sys/fs/cgroup", backend: backend, killTimeout: 2 * time.Second,
	}
	runtime := validSystemdPayloadBrokerRuntime()
	if err := operations.KillPayload(context.Background(), runtime); err != nil {
		t.Fatal(err)
	}
	if backend.killCalls != 1 || backend.killedUID != runtime.BootstrapUID ||
		backend.killedGID != runtime.BootstrapGID || backend.payloadUID != runtime.PayloadUID ||
		backend.killTimeout != 2*time.Second ||
		backend.killedPath != "system.slice/pride-host.service/runtime-0123456789abcdef01234567/payload-delegation/payload" {
		t.Fatalf("unexpected kill request: %+v", backend)
	}
}

func TestSystemdPayloadBrokerOperationsRejectsUnsafeRuntimeBeforeBackend(t *testing.T) {
	base := validSystemdPayloadBrokerRuntime()
	cases := []struct {
		name string
		edit func(*PayloadBrokerRuntime)
	}{
		{"desktop deployment", func(r *PayloadBrokerRuntime) { r.DeploymentMode = DeploymentDesktop }},
		{"path traversal", func(r *PayloadBrokerRuntime) { r.BootstrapPath = "../attacker/bootstrap" }},
		{"wrong unit subtree", func(r *PayloadBrokerRuntime) {
			r.BootstrapPath = "system.slice/other.service/runtime-0123456789abcdef01234567/bootstrap"
		}},
		{"invalid runtime name", func(r *PayloadBrokerRuntime) {
			r.BootstrapPath = "system.slice/pride-host.service/runtime-zzzzzzzzzzzzzzzzzzzzzzzz/bootstrap"
		}},
		{"shared bootstrap and payload uid", func(r *PayloadBrokerRuntime) { r.PayloadUID = r.BootstrapUID }},
		{"root payload uid", func(r *PayloadBrokerRuntime) { r.PayloadUID = 0 }},
		{"zero generation", func(r *PayloadBrokerRuntime) { r.Generation = 0 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := &payloadBrokerCgroupBackendStub{}
			operations := &SystemdPayloadBrokerOperations{
				reader:     payloadBrokerSystemdReaderStub{snapshot: validPayloadBrokerUnit()},
				cgroupRoot: "/sys/fs/cgroup", backend: backend,
			}
			runtime := base
			tc.edit(&runtime)
			if err := operations.CreatePayload(context.Background(), runtime); !errors.Is(err, ErrSystemdPayloadBrokerOperations) {
				t.Fatalf("CreatePayload() error = %v, want validation failure", err)
			}
			if backend.delegateCalls != 0 || backend.killCalls != 0 {
				t.Fatalf("invalid runtime reached backend: %+v", backend)
			}
		})
	}
}

func TestSystemdPayloadBrokerOperationsRequiresLiveDelegatedUnit(t *testing.T) {
	backend := &payloadBrokerCgroupBackendStub{}
	unit := validPayloadBrokerUnit()
	unit.ActiveState = "inactive"
	operations := &SystemdPayloadBrokerOperations{
		reader:     payloadBrokerSystemdReaderStub{snapshot: unit},
		cgroupRoot: "/sys/fs/cgroup", backend: backend,
	}
	if err := operations.CreatePayload(context.Background(), validSystemdPayloadBrokerRuntime()); !errors.Is(err, ErrSystemdPayloadBrokerOperations) {
		t.Fatalf("CreatePayload() error = %v, want inactive unit rejection", err)
	}
	if backend.delegateCalls != 0 {
		t.Fatalf("inactive unit reached backend: %+v", backend)
	}
}

func TestSystemdPayloadCgroupBackendRejectsNonCgroup2Filesystem(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "runtime"), 0755); err != nil {
		t.Fatal(err)
	}
	err := (osSystemdPayloadBrokerCgroupBackend{}).DelegatePayload(
		root, "runtime", 1200, 1200, 1201,
	)
	if err == nil {
		t.Fatal("DelegatePayload() unexpectedly accepted a non-cgroup2 filesystem")
	}
}

func TestSystemdPayloadBrokerOperationsPropagatesBackendFailures(t *testing.T) {
	backend := &payloadBrokerCgroupBackendStub{delegateErr: errors.New("chown denied")}
	operations := &SystemdPayloadBrokerOperations{
		reader:     payloadBrokerSystemdReaderStub{snapshot: validPayloadBrokerUnit()},
		cgroupRoot: "/sys/fs/cgroup", backend: backend,
	}
	if err := operations.CreatePayload(context.Background(), validSystemdPayloadBrokerRuntime()); !errors.Is(err, ErrSystemdPayloadBrokerOperations) {
		t.Fatalf("CreatePayload() error = %v, want wrapped backend failure", err)
	}
}
