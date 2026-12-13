//go:build linux

package identity

import (
	"errors"
	"testing"

	"pride-host/ipc"
)

func validFixture() (Registration, ipc.PeerEvidence) {
	reg := Registration{
		ID:"11111111111111111111111111111111", InstallationID:"installation-1", WorkloadID:"ai-module",
		PID:321, UID:1001, GID:1001, BootID:"boot-abc",
		ProcessGeneration:"boot-abc:98765",
		ExecutableIdentity:"2049:12345:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ExecutableSHA256:"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		CgroupPath:"/system.slice/pride-host.service/host-control/ai-module",
	}
	evidence := ipc.PeerEvidence{
		PID:reg.PID, UID:reg.UID, GID:reg.GID, BootID:reg.BootID,
		ProcessGeneration:reg.ProcessGeneration, ExecutableIdentity:reg.ExecutableIdentity,
		ExecutableSHA256:reg.ExecutableSHA256, CgroupPath:reg.CgroupPath,
	}
	return reg, evidence
}

func TestRegistryResolvesOnlyExactRegisteredProcessEvidence(t *testing.T) {
	reg, evidence := validFixture()
	registry := NewRegistry()
	if err := registry.Register(reg); err != nil { t.Fatal(err) }
	principal, err := registry.Resolve(evidence)
	if err != nil { t.Fatal(err) }
	if principal.RegistrationID != reg.ID || principal.InstallationID != reg.InstallationID || principal.WorkloadID != reg.WorkloadID {
		t.Fatalf("unexpected principal: %+v", principal)
	}
}

func TestRegistryRejectsUnregisteredOrChangedPeerEvidence(t *testing.T) {
	reg, evidence := validFixture()
	registry := NewRegistry()
	if _, err := registry.Resolve(evidence); !errors.Is(err, ErrPeerNotRegistered) { t.Fatalf("expected unregistered peer, got %v", err) }
	if err := registry.Register(reg); err != nil { t.Fatal(err) }

	cases := []struct{name string; mutate func(*ipc.PeerEvidence)}{
		{"pid", func(e *ipc.PeerEvidence){ e.PID++ }},
		{"uid", func(e *ipc.PeerEvidence){ e.UID++ }},
		{"gid", func(e *ipc.PeerEvidence){ e.GID++ }},
		{"boot", func(e *ipc.PeerEvidence){ e.BootID += "-other" }},
		{"generation", func(e *ipc.PeerEvidence){ e.ProcessGeneration += "-other" }},
		{"executable", func(e *ipc.PeerEvidence){ e.ExecutableIdentity += "-other" }},
		{"digest", func(e *ipc.PeerEvidence){ e.ExecutableSHA256 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" }},
		{"cgroup", func(e *ipc.PeerEvidence){ e.CgroupPath += "/other" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changed := evidence
			tc.mutate(&changed)
			if _, err := registry.Resolve(changed); !errors.Is(err, ErrPeerNotRegistered) {
				t.Fatalf("expected exact-evidence rejection, got %v", err)
			}
		})
	}
}

func TestRegistryRejectsDuplicateRegistrationAndProcess(t *testing.T) {
	reg, _ := validFixture()
	registry := NewRegistry()
	if err := registry.Register(reg); err != nil { t.Fatal(err) }
	if err := registry.Register(reg); !errors.Is(err, ErrRegistrationConflict) { t.Fatalf("expected ID conflict, got %v", err) }
	other := reg
	other.ID = "22222222222222222222222222222222"
	if err := registry.Register(other); !errors.Is(err, ErrRegistrationConflict) { t.Fatalf("expected process conflict, got %v", err) }
}

func TestRegistryRevocationImmediatelyBlocksResolution(t *testing.T) {
	reg, evidence := validFixture()
	registry := NewRegistry()
	if err := registry.Register(reg); err != nil { t.Fatal(err) }
	if err := registry.Revoke(reg.ID); err != nil { t.Fatal(err) }
	if _, err := registry.Resolve(evidence); !errors.Is(err, ErrPeerNotRegistered) { t.Fatalf("expected revoked peer rejection, got %v", err) }
	if err := registry.Revoke(reg.ID); err != nil { t.Fatalf("revoke should be idempotent: %v", err) }
}

func TestRegistryRejectsMalformedRegistration(t *testing.T) {
	reg, _ := validFixture()
	reg.ExecutableSHA256 = "not-a-digest"
	if err := NewRegistry().Register(reg); !errors.Is(err, ErrInvalidRegistration) { t.Fatalf("expected invalid registration, got %v", err) }
}

func TestNewRegistrationIDIsUniqueAndOpaque(t *testing.T) {
	first, err := NewRegistrationID()
	if err != nil { t.Fatal(err) }
	second, err := NewRegistrationID()
	if err != nil { t.Fatal(err) }
	if first == second || len(first) != 32 || len(second) != 32 { t.Fatalf("unexpected IDs %q and %q", first, second) }
}
