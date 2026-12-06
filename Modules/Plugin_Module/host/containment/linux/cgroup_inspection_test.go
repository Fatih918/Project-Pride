//go:build linux

package linux

import (
	"context"
	"errors"
	"testing"
	"testing/fstest"
)

func cgroupInspectionFilesystem() fstest.MapFS {
	filesystem := fstest.MapFS{}
	layout := validCgroupV2Layout()
	paths := []string{layout.ServiceRoot, layout.HostControl, layout.RuntimeRoot, layout.Bootstrap, layout.PayloadDelegation, layout.Payload}
	for _, nodePath := range paths {
		root := nodePath[1:]
		filesystem[root+"/cgroup.type"] = &fstest.MapFile{Data: []byte("domain\n")}
		filesystem[root+"/cgroup.procs"] = &fstest.MapFile{Data: []byte{}}
		filesystem[root+"/cgroup.events"] = &fstest.MapFile{Data: []byte("populated 0\nfrozen 0\n")}
		filesystem[root+"/cgroup.subtree_control"] = &fstest.MapFile{Data: []byte("cpu memory pids io\n")}
	}
	return filesystem
}

func TestInspectCgroupV2LayoutReportsReadOnlyObservations(t *testing.T) {
	result, err := InspectCgroupV2Layout(context.Background(), cgroupInspectionFilesystem(), validCgroupV2Layout())
	if err != nil {
		t.Fatal(err)
	}
	if !result.ReadOnly || result.ActivationAuthorized {
		t.Fatalf("inspection must remain read-only and non-authorizing: %+v", result)
	}
	if result.InternalProcessPlacement.State != EvidenceAvailable {
		t.Fatalf("internal process placement = %+v", result.InternalProcessPlacement)
	}
	if result.ControllerPropagation.State != EvidenceAvailable {
		t.Fatalf("controller propagation = %+v", result.ControllerPropagation)
	}
	for name, node := range result.Nodes {
		if node.Directory.State != EvidenceAvailable || node.Type.State != EvidenceAvailable {
			t.Fatalf("node %q was not verified: %+v", name, node)
		}
	}
}

func TestInspectCgroupV2LayoutExposesDirectProcessIDs(t *testing.T) {
	filesystem := cgroupInspectionFilesystem()
	filesystem["system.slice/pride-host.service/host-control/cgroup.procs"] = &fstest.MapFile{Data: []byte("42\n7\n")}

	result, err := InspectCgroupV2Layout(context.Background(), filesystem, validCgroupV2Layout())
	if err != nil {
		t.Fatal(err)
	}
	got := result.Nodes["host-control"].ProcessIDs
	if len(got) != 2 || got[0] != 42 || got[1] != 7 {
		t.Fatalf("direct process IDs = %v, want [42 7]", got)
	}
	if result.Nodes["host-control"].Processes.Detail != "2" {
		t.Fatalf("process count = %q, want 2", result.Nodes["host-control"].Processes.Detail)
	}
	if result.ActivationAuthorized {
		t.Fatal("process membership observation must never authorize activation")
	}
}

func TestInspectCgroupV2LayoutDoesNotTreatProcessesAsProof(t *testing.T) {
	filesystem := cgroupInspectionFilesystem()
	filesystem["system.slice/pride-host.service/runtime-abc123/payload-delegation/cgroup.procs"] = &fstest.MapFile{Data: []byte("123\n")}

	result, err := InspectCgroupV2Layout(context.Background(), filesystem, validCgroupV2Layout())
	if err != nil {
		t.Fatal(err)
	}
	if result.InternalProcessPlacement.State != EvidenceUnavailable {
		t.Fatalf("internal process placement = %+v, want unavailable", result.InternalProcessPlacement)
	}
	if result.ActivationAuthorized {
		t.Fatal("non-empty internal process observation authorized activation")
	}
}

func TestInspectCgroupV2LayoutReportsMissingNodeAndController(t *testing.T) {
	filesystem := cgroupInspectionFilesystem()
	delete(filesystem, "system.slice/pride-host.service/runtime-abc123/bootstrap/cgroup.type")
	filesystem["system.slice/pride-host.service/runtime-abc123/cgroup.subtree_control"] = &fstest.MapFile{Data: []byte("cpu memory\n")}

	result, err := InspectCgroupV2Layout(context.Background(), filesystem, validCgroupV2Layout())
	if err != nil {
		t.Fatal(err)
	}
	if result.Nodes["bootstrap"].Type.State != EvidenceUnknown {
		t.Fatalf("missing cgroup.type = %+v", result.Nodes["bootstrap"].Type)
	}
	if result.ControllerPropagation.State != EvidenceUnavailable {
		t.Fatalf("controller propagation = %+v, want unavailable", result.ControllerPropagation)
	}
}

func TestInspectCgroupV2LayoutRejectsInvalidLayout(t *testing.T) {
	layout := validCgroupV2Layout()
	layout.Payload = layout.PayloadDelegation
	_, err := InspectCgroupV2Layout(context.Background(), cgroupInspectionFilesystem(), layout)
	if !errors.Is(err, ErrInvalidCgroupV2Inspection) {
		t.Fatalf("error = %v, want ErrInvalidCgroupV2Inspection", err)
	}
}

func TestInspectCgroupV2LayoutHonorsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := InspectCgroupV2Layout(ctx, cgroupInspectionFilesystem(), validCgroupV2Layout())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestParseCgroupPopulatedRejectsMalformedData(t *testing.T) {
	for _, input := range []string{"", "frozen 0", "populated 2", "populated 0\npopulated 1"} {
		if _, err := parseCgroupPopulated(input); err == nil {
			t.Fatalf("parseCgroupPopulated(%q) unexpectedly succeeded", input)
		}
	}
}

func TestParseCgroupProcessesRejectsDuplicatePID(t *testing.T) {
	if _, err := parseCgroupProcesses("42\n42\n"); err == nil {
		t.Fatal("duplicate process ID unexpectedly succeeded")
	}
}

func TestCountCgroupProcessesRejectsInvalidPID(t *testing.T) {
	for _, input := range []string{"zero", "0", "12 x"} {
		if _, err := countCgroupProcesses(input); err == nil {
			t.Fatalf("countCgroupProcesses(%q) unexpectedly succeeded", input)
		}
	}
}
