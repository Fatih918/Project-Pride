//go:build linux

package linux

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

type runtimeProvisioningBackend struct {
	calls []string
	err   error
}

func (b *runtimeProvisioningBackend) Provision(_, runtimeName, hostControl string, hostPID int, limits CgroupResourceLimits) error {
	b.calls = append(b.calls, "provision:"+runtimeName)
	return b.err
}
func (b *runtimeProvisioningBackend) Verify(_, runtimeName, hostControl string, hostPID int, limits CgroupResourceLimits) error {
	b.calls = append(b.calls, "verify:"+runtimeName)
	return b.err
}
func (b *runtimeProvisioningBackend) Remove(_, runtimeName string) error {
	b.calls = append(b.calls, "remove:"+runtimeName)
	return b.err
}

func validSystemdProvisionRequest() CgroupProvisionRequest {
	request := validProvisionRequest()
	request.DeploymentMode = DeploymentSystemdService
	request.ManagerUnit = "pride-host.service"
	request.Generation = 4
	return request
}

func newTestSystemdRuntimeManager(reader SystemdUnitReader, backend *runtimeProvisioningBackend) *SystemdCgroupProvisioningManager {
	manager, err := NewSystemdCgroupProvisioningManager(reader, "/sys/fs/cgroup")
	if err != nil {
		panic(err)
	}
	manager.backend = backend
	manager.readHostCgroup = func() ([]byte, error) {
		return []byte("0::/system.slice/pride-host.service/host-control\n"), nil
	}
	return manager
}

func TestCgroupResourceLimitsRejectsIncompleteAndAmbiguousPolicies(t *testing.T) {
	valid := validProvisionRequest().ResourceLimits
	cases := []struct {
		name   string
		mutate func(*CgroupResourceLimits)
	}{
		{"zero CPU quota", func(v *CgroupResourceLimits) { v.CPUQuotaMicros = 0 }},
		{"invalid CPU period", func(v *CgroupResourceLimits) { v.CPUPeriodMicros = 999 }},
		{"zero memory", func(v *CgroupResourceLimits) { v.MemoryMaxBytes = 0 }},
		{"zero pids", func(v *CgroupResourceLimits) { v.PIDsMax = 0 }},
		{"missing IO device policy", func(v *CgroupResourceLimits) { v.IODevices = nil }},
		{"unbounded IO device", func(v *CgroupResourceLimits) { v.IODevices[0] = CgroupIODeviceLimit{Major: 8, Minor: 0} }},
		{"duplicate IO device", func(v *CgroupResourceLimits) { v.IODevices = append(v.IODevices, v.IODevices[0]) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy := valid
			policy.IODevices = append([]CgroupIODeviceLimit(nil), valid.IODevices...)
			tc.mutate(&policy)
			if policy.Validate() == nil {
				t.Fatal("invalid resource policy accepted")
			}
		})
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
}

func TestSystemdCgroupProvisioningManagerCreatesVerifiesAndRemovesGeneration(t *testing.T) {
	backend := &runtimeProvisioningBackend{}
	manager := newTestSystemdRuntimeManager(placementReader{unit: placementUnit()}, backend)
	request := validSystemdProvisionRequest()

	provisioned, err := manager.Provision(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	name := runtimeCgroupName(request)
	want := "system.slice/pride-host.service/" + name + "/bootstrap"
	if provisioned.RelativePath != want || provisioned.ManagerUnit != request.ManagerUnit {
		t.Fatalf("provisioned binding = %+v, want relative path %q", provisioned, want)
	}
	if err := manager.Verify(context.Background(), request, provisioned); err != nil {
		t.Fatal(err)
	}
	if err := manager.Remove(context.Background(), request, provisioned); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(backend.calls, []string{"provision:" + name, "verify:" + name, "remove:" + name}) {
		t.Fatalf("backend call order = %v", backend.calls)
	}
}

func TestSystemdCgroupProvisioningManagerRejectsHostOutsideHostControlBeforeMutation(t *testing.T) {
	backend := &runtimeProvisioningBackend{}
	manager := newTestSystemdRuntimeManager(placementReader{unit: placementUnit()}, backend)
	manager.readHostCgroup = func() ([]byte, error) {
		return []byte("0::/system.slice/pride-host.service\n"), nil
	}
	if _, err := manager.Provision(context.Background(), validSystemdProvisionRequest()); !errors.Is(err, ErrSystemdRuntimeCgroupProvisioning) {
		t.Fatalf("provision error = %v, want fail-closed rejection", err)
	}
	if len(backend.calls) != 0 {
		t.Fatalf("backend mutated before Host placement validation: %v", backend.calls)
	}
}

func TestSystemdCgroupProvisioningManagerRollsBackIfUnitChanges(t *testing.T) {
	first := placementUnit()
	second := placementUnit()
	second.ControlGroup = "/system.slice/replaced.service"
	reader := &changingPlacementReader{first: first, second: second}
	backend := &runtimeProvisioningBackend{}
	manager := newTestSystemdRuntimeManager(reader, backend)

	if _, err := manager.Provision(context.Background(), validSystemdProvisionRequest()); !errors.Is(err, ErrSystemdRuntimeCgroupProvisioning) {
		t.Fatalf("provision error = %v, want unit-change rejection", err)
	}
	if len(backend.calls) != 2 || backend.calls[0] != "provision:"+runtimeCgroupName(validSystemdProvisionRequest()) ||
		backend.calls[1] != "remove:"+runtimeCgroupName(validSystemdProvisionRequest()) {
		t.Fatalf("expected provisioning rollback after unit identity change, calls=%v", backend.calls)
	}
}

func TestSystemdCgroupProvisioningManagerRejectsUnsafeProvisionedPath(t *testing.T) {
	backend := &runtimeProvisioningBackend{}
	manager := newTestSystemdRuntimeManager(placementReader{unit: placementUnit()}, backend)
	request := validSystemdProvisionRequest()
	bad := ProvisionedCgroup{RelativePath: "../escape", ManagerUnit: request.ManagerUnit}
	if err := manager.Verify(context.Background(), request, bad); !errors.Is(err, ErrSystemdRuntimeCgroupProvisioning) {
		t.Fatalf("verify error = %v, want fail-closed rejection", err)
	}
}
