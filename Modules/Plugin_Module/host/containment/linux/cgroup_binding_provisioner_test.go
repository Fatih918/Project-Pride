//go:build linux

package linux

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
)

type provisionerTestStore struct {
	latest    CgroupBinding
	has       bool
	createErr error
	created   CgroupBinding
}

func (s *provisionerTestStore) Create(_ context.Context, binding CgroupBinding) error {
	if s.createErr != nil {
		return s.createErr
	}
	s.created, s.latest, s.has = binding, binding, true
	return nil
}
func (s *provisionerTestStore) GetLatest(_ context.Context, _ string) (CgroupBinding, error) {
	if !s.has {
		return CgroupBinding{}, ErrCgroupBindingMissing
	}
	return s.latest, nil
}
func (s *provisionerTestStore) Revoke(context.Context, string, int64, int64) error { return nil }

type provisionerTestManager struct {
	calls        []string
	result       ProvisionedCgroup
	provisionErr error
	verifyErr    error
	removeErr    error
}

func (m *provisionerTestManager) Provision(_ context.Context, request CgroupProvisionRequest) (ProvisionedCgroup, error) {
	m.calls = append(m.calls, "provision")
	if m.provisionErr != nil {
		return ProvisionedCgroup{}, m.provisionErr
	}
	if request.Generation < 1 {
		return ProvisionedCgroup{}, ErrCgroupProvisioningInvalid
	}
	return m.result, nil
}
func (m *provisionerTestManager) Verify(context.Context, CgroupProvisionRequest, ProvisionedCgroup) error {
	m.calls = append(m.calls, "verify")
	return m.verifyErr
}
func (m *provisionerTestManager) Remove(context.Context, CgroupProvisionRequest, ProvisionedCgroup) error {
	m.calls = append(m.calls, "remove")
	return m.removeErr
}

func validProvisionRequest() CgroupProvisionRequest {
	return CgroupProvisionRequest{
		Identity: lifecycle.RuntimeIdentity{InstanceID: "runtime-1", Artifact: lifecycle.RuntimeArtifact{
			PluginID: domain.PluginID("example.plugin"), PluginVersion: "1.0.0",
			SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		}},
		OperationID: "operation-1", HostSessionID: "host-session-1",
		DeploymentMode: DeploymentDesktop,
		ResourceLimits: CgroupResourceLimits{
			CPUQuotaMicros: 50000, CPUPeriodMicros: 100000,
			MemoryMaxBytes: 536870912, PIDsMax: 128,
			IODevices: []CgroupIODeviceLimit{{Major: 8, Minor: 0, RBPS: 10485760, WBPS: 10485760}},
		},
	}
}

func TestCgroupBindingProvisionerPublishesOnlyAfterVerification(t *testing.T) {
	store := &provisionerTestStore{}
	manager := &provisionerTestManager{result: ProvisionedCgroup{RelativePath: "pride/runtime-1", ManagerUnit: ""}}
	provisioner, err := NewCgroupBindingProvisioner(store, manager)
	if err != nil {
		t.Fatal(err)
	}
	provisioner.now = func() time.Time { return time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC) }

	binding, err := provisioner.ProvisionAndBind(context.Background(), validProvisionRequest())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(manager.calls, []string{"provision", "verify"}) {
		t.Fatalf("manager call order = %v", manager.calls)
	}
	if binding.Generation != 1 || binding.State != CgroupBindingReady || !store.has || store.created != binding {
		t.Fatalf("binding was not durably published after verification: %#v", binding)
	}
}

func TestCgroupBindingProvisionerRollsBackVerificationFailure(t *testing.T) {
	store := &provisionerTestStore{}
	manager := &provisionerTestManager{
		result:    ProvisionedCgroup{RelativePath: "pride/runtime-1"},
		verifyErr: errors.New("readback mismatch"),
	}
	provisioner, _ := NewCgroupBindingProvisioner(store, manager)
	_, err := provisioner.ProvisionAndBind(context.Background(), validProvisionRequest())
	if err == nil {
		t.Fatal("expected verification error")
	}
	if !reflect.DeepEqual(manager.calls, []string{"provision", "verify", "remove"}) {
		t.Fatalf("rollback order = %v", manager.calls)
	}
	if store.has {
		t.Fatal("unverified binding must not be published")
	}
}

func TestCgroupBindingProvisionerRollsBackBindingPersistenceFailure(t *testing.T) {
	store := &provisionerTestStore{createErr: errors.New("sqlite unavailable")}
	manager := &provisionerTestManager{result: ProvisionedCgroup{RelativePath: "pride/runtime-1"}}
	provisioner, _ := NewCgroupBindingProvisioner(store, manager)
	_, err := provisioner.ProvisionAndBind(context.Background(), validProvisionRequest())
	if err == nil {
		t.Fatal("expected persistence error")
	}
	if !reflect.DeepEqual(manager.calls, []string{"provision", "verify", "remove"}) {
		t.Fatalf("rollback order = %v", manager.calls)
	}
}

func TestCgroupBindingProvisionerRejectsExistingReadyBinding(t *testing.T) {
	ready := CgroupBinding{
		Identity: validProvisionRequest().Identity, OperationID: "old-operation", HostSessionID: "host-session-1",
		Generation: 1, Revision: 1, DeploymentMode: DeploymentDesktop,
		RelativePath: "pride/runtime-1", State: CgroupBindingReady,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	store := &provisionerTestStore{latest: ready, has: true}
	manager := &provisionerTestManager{}
	provisioner, _ := NewCgroupBindingProvisioner(store, manager)
	_, err := provisioner.ProvisionAndBind(context.Background(), validProvisionRequest())
	if !errors.Is(err, ErrCgroupProvisioningConflict) {
		t.Fatalf("got %v", err)
	}
	if len(manager.calls) != 0 {
		t.Fatalf("manager must not be called: %v", manager.calls)
	}
}

func TestCgroupBindingProvisionerRejectsUnsafeManagerPathAndRollsBack(t *testing.T) {
	store := &provisionerTestStore{}
	manager := &provisionerTestManager{result: ProvisionedCgroup{RelativePath: "../escape"}}
	provisioner, _ := NewCgroupBindingProvisioner(store, manager)
	_, err := provisioner.ProvisionAndBind(context.Background(), validProvisionRequest())
	if !errors.Is(err, ErrCgroupProvisioningInvalid) {
		t.Fatalf("got %v", err)
	}
	if !reflect.DeepEqual(manager.calls, []string{"provision", "remove"}) {
		t.Fatalf("rollback order = %v", manager.calls)
	}
	if store.has {
		t.Fatal("unsafe path must not be persisted")
	}
}

func TestCgroupBindingProvisionerReportsRollbackFailure(t *testing.T) {
	store := &provisionerTestStore{}
	manager := &provisionerTestManager{
		result:    ProvisionedCgroup{RelativePath: "pride/runtime-1"},
		verifyErr: errors.New("verify failed"), removeErr: errors.New("remove failed"),
	}
	provisioner, _ := NewCgroupBindingProvisioner(store, manager)
	_, err := provisioner.ProvisionAndBind(context.Background(), validProvisionRequest())
	if !errors.Is(err, ErrCgroupProvisioningRollback) {
		t.Fatalf("got %v", err)
	}
}

func TestCgroupProvisionRequestRequiresTrustedResourceLimits(t *testing.T) {
	request := validProvisionRequest()
	request.ResourceLimits = CgroupResourceLimits{}
	if !errors.Is(request.Validate(), ErrCgroupProvisioningInvalid) {
		t.Fatalf("request validation error = %v, want ErrCgroupProvisioningInvalid", request.Validate())
	}
	request = validProvisionRequest()
	request.ResourceLimits.IODevices[0].Major = 0
	request.ResourceLimits.IODevices[0].Minor = 0
	if request.Validate() == nil {
		t.Fatal("request accepted an invalid IO device identity")
	}
}
