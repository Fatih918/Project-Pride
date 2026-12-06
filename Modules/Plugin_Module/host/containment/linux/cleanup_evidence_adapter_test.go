//go:build linux

package linux

import (
	"context"
	"testing"
	"testing/fstest"
	"time"

	"pride-plugin-module/host/runtimeattachment"
)

type testCgroupLayoutResolver struct {
	layout CgroupV2Layout
	err    error
	calls  int
}

func (r *testCgroupLayoutResolver) ResolveCgroupV2Layout(context.Context, runtimeattachment.Record) (CgroupV2Layout, error) {
	r.calls++
	return r.layout, r.err
}

func validContainmentRecord() runtimeattachment.Record {
	now := time.Now().UTC()
	return runtimeattachment.Record{
		Identity: runtimeattachment.RuntimeIdentity{
			InstanceID: "instance-1", PluginID: "plugin-1", PluginVersion: "1.0.0",
			ArtifactSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
		State: runtimeattachment.StateReleasing, AttachmentGeneration: 1, Revision: 3,
		Platform: "linux", HostSessionID: "host-session",
		Process: runtimeattachment.ProcessLocator{
			PID: 1234, ProcessGeneration: "boot:start", OSIdentity: "uid:1000",
			ExecutableIdentity: "device:inode:sha256",
		},
		WorkspaceLocator: "/workspace", EndpointLocator: "/endpoint",
		LaunchOperationID: "launch-1", CreatedAt: now, UpdatedAt: now,
	}
}

func TestLinuxContainmentEvidenceAdapterMapsEmptySubtrees(t *testing.T) {
	resolver := &testCgroupLayoutResolver{layout: validCgroupV2Layout()}
	adapter, err := NewLinuxContainmentEvidenceAdapter(cgroupInspectionFilesystem(), resolver)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := adapter.InspectContainment(context.Background(), validContainmentRecord())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.RuntimeBoundary != runtimeattachment.ContainmentEmpty ||
		snapshot.PayloadBoundary != runtimeattachment.ContainmentEmpty || snapshot.ObservedAt.IsZero() {
		t.Fatalf("snapshot = %+v, want fresh empty runtime and payload boundaries", snapshot)
	}
	if resolver.calls != 1 {
		t.Fatalf("resolver calls = %d, want 1", resolver.calls)
	}
}

func TestLinuxContainmentEvidenceAdapterMapsPopulatedDescendant(t *testing.T) {
	filesystem := cgroupInspectionFilesystem()
	filesystem["system.slice/pride-host.service/runtime-abc123/cgroup.events"] =
		&fstest.MapFile{Data: []byte("populated 1\nfrozen 0\n")}
	resolver := &testCgroupLayoutResolver{layout: validCgroupV2Layout()}
	adapter, err := NewLinuxContainmentEvidenceAdapter(filesystem, resolver)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := adapter.InspectContainment(context.Background(), validContainmentRecord())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.RuntimeBoundary != runtimeattachment.ContainmentPopulated {
		t.Fatalf("runtime boundary = %s, want POPULATED", snapshot.RuntimeBoundary)
	}
}

func TestLinuxContainmentEvidenceAdapterKeepsMissingEventsUnknown(t *testing.T) {
	filesystem := cgroupInspectionFilesystem()
	delete(filesystem, "system.slice/pride-host.service/runtime-abc123/cgroup.events")
	adapter, err := NewLinuxContainmentEvidenceAdapter(filesystem, &testCgroupLayoutResolver{layout: validCgroupV2Layout()})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := adapter.InspectContainment(context.Background(), validContainmentRecord())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.RuntimeBoundary != runtimeattachment.ContainmentUnknown {
		t.Fatalf("runtime boundary = %s, want UNKNOWN", snapshot.RuntimeBoundary)
	}
}
