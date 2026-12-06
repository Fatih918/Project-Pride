//go:build linux

package linux

import (
	"context"
	"errors"
	"io/fs"
	"syscall"
	"testing"
	"testing/fstest"
)

type cgroupMetadataFS struct {
	base     fs.FS
	metadata map[string]fs.FileInfo
}

func (filesystem cgroupMetadataFS) Open(name string) (fs.File, error) {
	return filesystem.base.Open(name)
}

func (filesystem cgroupMetadataFS) Stat(name string) (fs.FileInfo, error) {
	info, err := fs.Stat(filesystem.base, name)
	if err != nil {
		return nil, err
	}
	if metadata, ok := filesystem.metadata[name]; ok {
		return metadata, nil
	}
	return info, nil
}

type cgroupMetadataFileInfo struct {
	fs.FileInfo
	sys any
}

func (info cgroupMetadataFileInfo) Sys() any {
	return info.sys
}

func metadataFilesystem(uid, gid, mode uint32) cgroupMetadataFS {
	base := cgroupInspectionFilesystem()
	metadata := make(map[string]fs.FileInfo)
	layout := validCgroupV2Layout()
	for _, nodePath := range []string{
		layout.ServiceRoot, layout.HostControl, layout.RuntimeRoot,
		layout.Bootstrap, layout.PayloadDelegation, layout.Payload,
	} {
		name := nodePath[1:]
		info, err := fs.Stat(base, name)
		if err != nil {
			panic(err)
		}
		metadata[name] = cgroupMetadataFileInfo{
			FileInfo: info,
			sys: &syscall.Stat_t{Uid: uid, Gid: gid, Mode: mode},
		}
	}
	return cgroupMetadataFS{base: base, metadata: metadata}
}

func TestInspectCgroupV2MetadataReportsKernelOwnershipMetadata(t *testing.T) {
	filesystem := metadataFilesystem(1001, 2002, syscall.S_IFDIR|0750)
	result, err := InspectCgroupV2Metadata(context.Background(), filesystem, validCgroupV2Layout())
	if err != nil {
		t.Fatal(err)
	}
	if !result.ReadOnly || result.ActivationAuthorized {
		t.Fatalf("metadata inspection must remain read-only and non-authorizing: %+v", result)
	}
	for name, node := range result.Nodes {
		if node.Metadata.State != EvidenceAvailable {
			t.Fatalf("node %q metadata = %+v", name, node.Metadata)
		}
		if node.UID != 1001 || node.GID != 2002 || node.Mode != 0750 {
			t.Fatalf("node %q metadata = uid:%d gid:%d mode:%#o", name, node.UID, node.GID, node.Mode)
		}
	}
}

func TestInspectCgroupV2MetadataKeepsUnavailableAndUnknownDistinct(t *testing.T) {
	base := cgroupInspectionFilesystem()
	for _, name := range []string{"cgroup.type", "cgroup.procs", "cgroup.events", "cgroup.subtree_control"} {\n\t\tdelete(base, "system.slice/pride-host.service/runtime-abc123/bootstrap/"+name)\n\t}
	filesystem := cgroupMetadataFS{base: base, metadata: map[string]fs.FileInfo{}}
	result, err := InspectCgroupV2Metadata(context.Background(), filesystem, validCgroupV2Layout())
	if err != nil {
		t.Fatal(err)
	}
	if result.Nodes["bootstrap"].Metadata.State != EvidenceUnavailable {
		t.Fatalf("missing directory metadata = %+v", result.Nodes["bootstrap"].Metadata)
	}
	if result.Nodes["service-root"].Metadata.State != EvidenceUnknown {
		t.Fatalf("unavailable stat metadata = %+v, want unknown", result.Nodes["service-root"].Metadata)
	}
}

func TestInspectCgroupV2MetadataReturnsUnknownWithoutLinuxStat(t *testing.T) {
	result, err := InspectCgroupV2Metadata(context.Background(), cgroupInspectionFilesystem(), validCgroupV2Layout())
	if err != nil {
		t.Fatal(err)
	}
	if result.Nodes["service-root"].Metadata.State != EvidenceUnknown {
		t.Fatalf("metadata = %+v, want unknown when Sys has no Linux stat", result.Nodes["service-root"].Metadata)
	}
}

func TestInspectCgroupV2MetadataRejectsInvalidLayout(t *testing.T) {
	layout := validCgroupV2Layout()
	layout.Payload = layout.PayloadDelegation
	_, err := InspectCgroupV2Metadata(context.Background(), metadataFilesystem(1, 1, 0750), layout)
	if !errors.Is(err, ErrInvalidCgroupV2Inspection) {
		t.Fatalf("error = %v, want ErrInvalidCgroupV2Inspection", err)
	}
}

func TestInspectCgroupV2MetadataHonorsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := InspectCgroupV2Metadata(ctx, metadataFilesystem(1, 1, 0750), validCgroupV2Layout())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}
