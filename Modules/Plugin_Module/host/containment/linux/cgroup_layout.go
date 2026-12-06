//go:build linux

package linux

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

var ErrInvalidCgroupV2Layout = errors.New("invalid cgroup v2 runtime layout")

// CgroupV2Layout describes the intended directory topology for one runtime.
// It is a structural contract only: validating these paths does not create
// cgroups or prove live ownership, process placement, delegation, or cleanup.
type CgroupV2Layout struct {
	ServiceRoot       string
	HostControl       string
	RuntimeRoot       string
	Bootstrap         string
	PayloadDelegation string
	Payload           string
}

// ValidateCgroupV2Layout verifies the required parent/child relationships and
// rejects ambiguous or escaping paths before any future cgroup mutation layer
// is allowed to consume the layout.
func ValidateCgroupV2Layout(layout CgroupV2Layout) error {
	paths := []struct {
		name  string
		value string
	}{
		{"service root", layout.ServiceRoot},
		{"Host control", layout.HostControl},
		{"runtime root", layout.RuntimeRoot},
		{"Bootstrap", layout.Bootstrap},
		{"payload delegation", layout.PayloadDelegation},
		{"payload", layout.Payload},
	}
	for _, item := range paths {
		if !validAbsoluteCleanPath(item.value) || item.value == "/" {
			return fmt.Errorf("%w: %s path must be a clean absolute non-root path", ErrInvalidCgroupV2Layout, item.name)
		}
	}

	if !directCgroupChild(layout.HostControl, layout.ServiceRoot) {
		return fmt.Errorf("%w: Host control must be a direct child of the service root", ErrInvalidCgroupV2Layout)
	}
	if !directCgroupChild(layout.RuntimeRoot, layout.ServiceRoot) {
		return fmt.Errorf("%w: runtime root must be a direct child of the service root", ErrInvalidCgroupV2Layout)
	}
	if layout.HostControl == layout.RuntimeRoot {
		return fmt.Errorf("%w: Host control and runtime root must be distinct", ErrInvalidCgroupV2Layout)
	}
	if !directCgroupChild(layout.Bootstrap, layout.RuntimeRoot) {
		return fmt.Errorf("%w: Bootstrap must be a direct child of the runtime root", ErrInvalidCgroupV2Layout)
	}
	if !directCgroupChild(layout.PayloadDelegation, layout.RuntimeRoot) {
		return fmt.Errorf("%w: payload delegation must be a direct child of the runtime root", ErrInvalidCgroupV2Layout)
	}
	if layout.Bootstrap == layout.PayloadDelegation {
		return fmt.Errorf("%w: Bootstrap and payload delegation must be distinct siblings", ErrInvalidCgroupV2Layout)
	}
	if !directCgroupChild(layout.Payload, layout.PayloadDelegation) {
		return fmt.Errorf("%w: payload must be a direct child of the payload delegation boundary", ErrInvalidCgroupV2Layout)
	}

	seen := make(map[string]string, len(paths))
	for _, item := range paths {
		if previous, exists := seen[item.value]; exists {
			return fmt.Errorf("%w: %s and %s paths alias", ErrInvalidCgroupV2Layout, previous, item.name)
		}
		seen[item.value] = item.name
	}
	return nil
}

func directCgroupChild(child, parent string) bool {
	if !strings.HasPrefix(child, strings.TrimSuffix(parent, "/")+"/") {
		return false
	}
	return path.Dir(child) == parent
}
