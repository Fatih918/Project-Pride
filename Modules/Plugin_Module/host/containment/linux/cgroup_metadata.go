//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"syscall"
)

// CgroupFilesystemMetadata is the kernel-reported metadata for one cgroup
// directory. UID/GID and mode are observations only; they do not prove
// delegated write authority or exclusive ownership.
type CgroupFilesystemMetadata struct {
	UID  uint32
	GID  uint32
	Mode uint32
}

// CgroupMetadataObservation reports metadata for one configured cgroup node.
type CgroupMetadataObservation struct {
	Path     string
	Metadata Evidence
	UID      uint32
	GID      uint32
	Mode     uint32
}

// CgroupV2MetadataInspection is a read-only, point-in-time metadata snapshot.
// It never authorizes runtime activation.
type CgroupV2MetadataInspection struct {
	Nodes                map[string]CgroupMetadataObservation
	ReadOnly             bool
	ActivationAuthorized bool
}

// InspectCgroupV2Metadata reads filesystem UID, GID, and permission bits for
// each cgroup directory in layout. It does not probe write access, change
// metadata, or infer which component has effective control authority.
func InspectCgroupV2Metadata(
	ctx context.Context,
	filesystem fs.FS,
	layout CgroupV2Layout,
) (CgroupV2MetadataInspection, error) {
	if ctx == nil || filesystem == nil {
		return CgroupV2MetadataInspection{}, errors.New("cgroup metadata inspection requires context and filesystem")
	}
	if err := ValidateCgroupV2Layout(layout); err != nil {
		return CgroupV2MetadataInspection{}, fmt.Errorf("%w: %v", ErrInvalidCgroupV2Inspection, err)
	}

	result := CgroupV2MetadataInspection{
		Nodes:                make(map[string]CgroupMetadataObservation, 6),
		ReadOnly:             true,
		ActivationAuthorized: false,
	}
	nodes := map[string]string{
		"service-root":       layout.ServiceRoot,
		"host-control":       layout.HostControl,
		"runtime-root":       layout.RuntimeRoot,
		"bootstrap":          layout.Bootstrap,
		"payload-delegation": layout.PayloadDelegation,
		"payload":            layout.Payload,
	}
	for name, nodePath := range nodes {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		result.Nodes[name] = inspectCgroupMetadata(filesystem, nodePath)
	}
	return result, nil
}

func inspectCgroupMetadata(filesystem fs.FS, nodePath string) CgroupMetadataObservation {
	observation := CgroupMetadataObservation{Path: nodePath}
	root := strings.TrimPrefix(path.Clean(nodePath), "/")
	info, err := fs.Stat(filesystem, root)
	if err != nil {
		state := EvidenceUnknown
		if errors.Is(err, fs.ErrNotExist) {
			state = EvidenceUnavailable
		}
		observation.Metadata = Evidence{State: state, Detail: "cannot inspect cgroup directory metadata: " + err.Error()}
		return observation
	}
	if !info.IsDir() {
		observation.Metadata = Evidence{State: EvidenceUnavailable, Detail: "path is not a directory"}
		return observation
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil {
		observation.Metadata = Evidence{State: EvidenceUnknown, Detail: "filesystem did not expose Linux stat ownership metadata"}
		return observation
	}
	observation.UID = stat.Uid
	observation.GID = stat.Gid
	observation.Mode = stat.Mode & 07777
	observation.Metadata = Evidence{
		State:  EvidenceAvailable,
		Detail: fmt.Sprintf("uid=%d gid=%d mode=%#o", observation.UID, observation.GID, observation.Mode),
	}
	return observation
}
