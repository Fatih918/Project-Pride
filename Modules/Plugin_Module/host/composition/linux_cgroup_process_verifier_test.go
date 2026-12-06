//go:build linux

package composition

import (
	"context"
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	linuxcontainment "pride-plugin-module/host/containment/linux"
	"pride-plugin-module/host/runtimeattachment"
)

type stubLinuxProcessIdentity struct {
	presence runtimeattachment.ProcessPresence
	err      error
	calls    int
	onVerify func()
	locator  runtimeattachment.ProcessLocator
}

func (s *stubLinuxProcessIdentity) Capture(context.Context, runtimeattachment.ProcessHandle, string) (runtimeattachment.ProcessLocator, error) {
	return runtimeattachment.ProcessLocator{}, errors.New("Capture must not be called by membership verification")
}

func (s *stubLinuxProcessIdentity) Verify(_ context.Context, locator runtimeattachment.ProcessLocator) (runtimeattachment.ProcessPresence, error) {
	s.calls++
	s.locator = locator
	if s.onVerify != nil {
		s.onVerify()
	}
	return s.presence, s.err
}

func linuxVerifierLayout() linuxcontainment.CgroupV2Layout {
	return linuxcontainment.CgroupV2Layout{
		ServiceRoot:       "/system.slice/pride-host.service",
		HostControl:       "/system.slice/pride-host.service/host-control",
		RuntimeRoot:       "/system.slice/pride-host.service/runtime-abc123",
		Bootstrap:         "/system.slice/pride-host.service/runtime-abc123/bootstrap",
		PayloadDelegation: "/system.slice/pride-host.service/runtime-abc123/payload-delegation",
		Payload:           "/system.slice/pride-host.service/runtime-abc123/payload-delegation/payload",
	}
}

func linuxVerifierFilesystem(payloadPIDs string) fstest.MapFS {
	filesystem := fstest.MapFS{}
	layout := linuxVerifierLayout()
	paths := []string{
		layout.ServiceRoot,
		layout.HostControl,
		layout.RuntimeRoot,
		layout.Bootstrap,
		layout.PayloadDelegation,
		layout.Payload,
	}
	for _, nodePath := range paths {
		root := nodePath[1:]
		filesystem[root+"/cgroup.type"] = &fstest.MapFile{Data: []byte("domain\n")}
		filesystem[root+"/cgroup.procs"] = &fstest.MapFile{Data: []byte{}}
		filesystem[root+"/cgroup.events"] = &fstest.MapFile{Data: []byte("populated 0\nfrozen 0\n")}
		filesystem[root+"/cgroup.subtree_control"] = &fstest.MapFile{Data: []byte("cpu memory pids io\n")}
	}
	payloadRoot := layout.Payload[1:]
	filesystem[payloadRoot+"/cgroup.procs"] = &fstest.MapFile{Data: []byte(payloadPIDs)}
	return filesystem
}

func linuxVerifierRecord() runtimeattachment.Record {
	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	return runtimeattachment.Record{
		Identity: runtimeattachment.RuntimeIdentity{
			InstanceID:     "instance-1",
			PluginID:       "plugin.example",
			PluginVersion:  "1.0.0",
			ArtifactSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
		State:                runtimeattachment.StateSpawned,
		AttachmentGeneration: 1,
		Revision:             2,
		Platform:             "linux",
		HostSessionID:        "host-session-1",
		Process: runtimeattachment.ProcessLocator{
			PID:                42,
			ProcessGeneration:  "boot-id:12345",
			OSIdentity:         "1000",
			ExecutableIdentity: "1:2:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
		WorkspaceLocator:  "workspace://instance-1",
		EndpointLocator:   "endpoint://instance-1",
		LaunchOperationID: "launch-1",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
}

func TestLinuxCgroupProcessVerifierCorrelatesMembershipAndExactIdentity(t *testing.T) {
	filesystem := linuxVerifierFilesystem("42\n")
	identity := &stubLinuxProcessIdentity{presence: runtimeattachment.ProcessPresent}
	verifier, err := NewLinuxCgroupProcessVerifier(filesystem, linuxVerifierLayout(), identity)
	if err != nil {
		t.Fatal(err)
	}

	result, err := verifier.VerifyPayloadProcess(context.Background(), linuxVerifierRecord())
	if err != nil {
		t.Fatal(err)
	}
	if identity.calls != 1 {
		t.Fatalf("identity Verify calls = %d, want 1", identity.calls)
	}
	if identity.locator != linuxVerifierRecord().Process {
		t.Fatalf("verified locator = %+v, want durable attachment locator %+v", identity.locator, linuxVerifierRecord().Process)
	}
	if result.BeforeMembership.State != linuxcontainment.EvidenceAvailable ||
		result.AfterMembership.State != linuxcontainment.EvidenceAvailable ||
		result.ProcessPresence != runtimeattachment.ProcessPresent ||
		!result.IdentityAndMembershipOK {
		t.Fatalf("verification result = %+v, want matching before/after membership and process identity", result)
	}
	if !result.ReadOnly || result.ActivationAuthorized {
		t.Fatalf("verification must remain read-only and non-authorizing: %+v", result)
	}
}

func TestLinuxCgroupProcessVerifierDoesNotVerifyPIDOutsidePayload(t *testing.T) {
	filesystem := linuxVerifierFilesystem("7\n")
	identity := &stubLinuxProcessIdentity{presence: runtimeattachment.ProcessPresent}
	verifier, err := NewLinuxCgroupProcessVerifier(filesystem, linuxVerifierLayout(), identity)
	if err != nil {
		t.Fatal(err)
	}

	result, err := verifier.VerifyPayloadProcess(context.Background(), linuxVerifierRecord())
	if err != nil {
		t.Fatal(err)
	}
	if identity.calls != 0 {
		t.Fatalf("identity Verify calls = %d, want 0 for unmatched PID", identity.calls)
	}
	if result.BeforeMembership.State != linuxcontainment.EvidenceUnavailable ||
		result.ProcessPresence != runtimeattachment.ProcessUnknown ||
		result.IdentityAndMembershipOK {
		t.Fatalf("verification result = %+v, want unverified membership mismatch", result)
	}
}

func TestLinuxCgroupProcessVerifierRequiresMembershipAfterIdentityCheck(t *testing.T) {
	filesystem := linuxVerifierFilesystem("42\n")
	payloadProcs := linuxVerifierLayout().Payload[1:] + "/cgroup.procs"
	identity := &stubLinuxProcessIdentity{
		presence: runtimeattachment.ProcessPresent,
		onVerify: func() {
			filesystem[payloadProcs] = &fstest.MapFile{Data: []byte("43\n")}
		},
	}
	verifier, err := NewLinuxCgroupProcessVerifier(filesystem, linuxVerifierLayout(), identity)
	if err != nil {
		t.Fatal(err)
	}

	result, err := verifier.VerifyPayloadProcess(context.Background(), linuxVerifierRecord())
	if err != nil {
		t.Fatal(err)
	}
	if result.BeforeMembership.State != linuxcontainment.EvidenceAvailable ||
		result.AfterMembership.State != linuxcontainment.EvidenceUnavailable ||
		result.ProcessPresence != runtimeattachment.ProcessPresent ||
		result.IdentityAndMembershipOK {
		t.Fatalf("verification result = %+v, want post-verification membership mismatch", result)
	}
}

func TestLinuxCgroupProcessVerifierDoesNotTreatAbsentIdentityAsVerified(t *testing.T) {
	filesystem := linuxVerifierFilesystem("42\n")
	identity := &stubLinuxProcessIdentity{presence: runtimeattachment.ProcessAbsent}
	verifier, err := NewLinuxCgroupProcessVerifier(filesystem, linuxVerifierLayout(), identity)
	if err != nil {
		t.Fatal(err)
	}

	result, err := verifier.VerifyPayloadProcess(context.Background(), linuxVerifierRecord())
	if err != nil {
		t.Fatal(err)
	}
	if result.ProcessPresence != runtimeattachment.ProcessAbsent ||
		result.AfterMembership.State != "" ||
		result.IdentityAndMembershipOK {
		t.Fatalf("verification result = %+v, want absent process identity without verified placement", result)
	}
}

func TestLinuxCgroupProcessVerifierRejectsInvalidAttachmentAndDependencies(t *testing.T) {
	if _, err := NewLinuxCgroupProcessVerifier(nil, linuxVerifierLayout(), &stubLinuxProcessIdentity{}); !errors.Is(err, runtimeattachment.ErrInvalidRecord) {
		t.Fatalf("nil filesystem error = %v, want ErrInvalidRecord", err)
	}
	if _, err := NewLinuxCgroupProcessVerifier(linuxVerifierFilesystem("42\n"), linuxVerifierLayout(), nil); !errors.Is(err, runtimeattachment.ErrInvalidRecord) {
		t.Fatalf("nil identity error = %v, want ErrInvalidRecord", err)
	}
	if _, err := NewLinuxCgroupProcessVerifier(linuxVerifierFilesystem("42\n"), linuxcontainment.CgroupV2Layout{}, &stubLinuxProcessIdentity{}); !errors.Is(err, ErrLinuxProcessVerification) {
		t.Fatalf("invalid layout error = %v, want ErrLinuxProcessVerification", err)
	}

	identity := &stubLinuxProcessIdentity{presence: runtimeattachment.ProcessPresent}
	verifier, err := NewLinuxCgroupProcessVerifier(linuxVerifierFilesystem("42\n"), linuxVerifierLayout(), identity)
	if err != nil {
		t.Fatal(err)
	}
	record := linuxVerifierRecord()
	record.Platform = "windows"
	if _, err := verifier.VerifyPayloadProcess(context.Background(), record); !errors.Is(err, runtimeattachment.ErrInvalidRecord) {
		t.Fatalf("wrong platform error = %v, want ErrInvalidRecord", err)
	}
	if identity.calls != 0 {
		t.Fatalf("identity Verify calls = %d, want 0 for invalid record", identity.calls)
	}
}

func TestLinuxCgroupProcessVerifierPreservesUnknownMembership(t *testing.T) {
	filesystem := linuxVerifierFilesystem("42\n")
	delete(filesystem, linuxVerifierLayout().Payload[1:]+"/cgroup.procs")
	identity := &stubLinuxProcessIdentity{presence: runtimeattachment.ProcessPresent}
	verifier, err := NewLinuxCgroupProcessVerifier(filesystem, linuxVerifierLayout(), identity)
	if err != nil {
		t.Fatal(err)
	}

	result, err := verifier.VerifyPayloadProcess(context.Background(), linuxVerifierRecord())
	if err != nil {
		t.Fatal(err)
	}
	if result.BeforeMembership.State != linuxcontainment.EvidenceUnknown ||
		identity.calls != 0 ||
		result.IdentityAndMembershipOK {
		t.Fatalf("verification result = %+v, identity calls = %d; want unknown membership and no identity lookup", result, identity.calls)
	}
}

var _ fs.FS = fstest.MapFS{}
