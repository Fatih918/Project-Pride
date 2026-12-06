//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"pride-plugin-module/lifecycle"
)

var ErrCgroupBindingNotAuthorized = errors.New("Host cgroup binding is not authorized for this deployment")

// DesktopCgroupAuthority is implemented by an independent Host-owned manager
// or broker. It must verify that the binding belongs to its managed subtree
// and that cleanup remains possible after the Host process exits.
type DesktopCgroupAuthority interface {
	VerifyDesktopCgroupBinding(context.Context, CgroupBinding, string) error
}

// SQLiteBootstrapCgroupPathResolver resolves only the latest durable READY
// binding, then independently validates its deployment-specific authority.
// The cgroup mount root and authority adapters come from trusted composition.
type SQLiteBootstrapCgroupPathResolver struct {
	store            CgroupBindingStore
	mode             DeploymentMode
	cgroupRoot       string
	hostSessionID    string
	systemdReader    SystemdUnitReader
	desktopAuthority DesktopCgroupAuthority
}

func NewSQLiteBootstrapCgroupPathResolver(
	store CgroupBindingStore,
	mode DeploymentMode,
	cgroupRoot string,
	hostSessionID string,
	systemdReader SystemdUnitReader,
	desktopAuthority DesktopCgroupAuthority,
) (*SQLiteBootstrapCgroupPathResolver, error) {
	if store == nil || (mode != DeploymentSystemdService && mode != DeploymentDesktop) ||
		!filepath.IsAbs(cgroupRoot) || filepath.Clean(cgroupRoot) != cgroupRoot || cgroupRoot == string(filepath.Separator) || strings.TrimSpace(hostSessionID) == "" || len(hostSessionID) > 128 {
		return nil, ErrCgroupBindingNotAuthorized
	}
	if mode == DeploymentSystemdService && (systemdReader == nil || desktopAuthority != nil) {
		return nil, ErrCgroupBindingNotAuthorized
	}
	if mode == DeploymentDesktop && (desktopAuthority == nil || systemdReader != nil) {
		return nil, ErrCgroupBindingNotAuthorized
	}
	return &SQLiteBootstrapCgroupPathResolver{
		store: store, mode: mode, cgroupRoot: cgroupRoot, hostSessionID: hostSessionID,
		systemdReader: systemdReader, desktopAuthority: desktopAuthority,
	}, nil
}

func (r *SQLiteBootstrapCgroupPathResolver) ResolveBootstrapCgroupPath(
	ctx context.Context,
	request lifecycle.RuntimeStartRequest,
) (string, error) {
	if r == nil || ctx == nil || request.Validate() != nil {
		return "", ErrCgroupBindingNotAuthorized
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	binding, err := r.store.GetLatest(ctx, request.Identity.InstanceID)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrCgroupBindingNotAuthorized, err)
	}
	if binding.Validate() != nil || binding.State != CgroupBindingReady ||
		binding.Identity.InstanceID != request.Identity.InstanceID ||
		binding.Identity.Artifact != request.Identity.Artifact ||
		binding.OperationID != request.OperationID || binding.HostSessionID != r.hostSessionID || binding.DeploymentMode != r.mode {
		return "", ErrCgroupBindingNotAuthorized
	}
	absolutePath := filepath.Join(r.cgroupRoot, filepath.FromSlash(binding.RelativePath))
	relative, err := filepath.Rel(r.cgroupRoot, absolutePath)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) ||
		filepath.Clean(absolutePath) != absolutePath {
		return "", ErrCgroupBindingNotAuthorized
	}
	switch r.mode {
	case DeploymentSystemdService:
		if binding.ManagerUnit == "" || !validSystemdServiceName(binding.ManagerUnit) {
			return "", ErrCgroupBindingNotAuthorized
		}
		if err := r.verifySystemdBinding(ctx, binding); err != nil {
			return "", err
		}
	case DeploymentDesktop:
		if binding.ManagerUnit != "" {
			return "", ErrCgroupBindingNotAuthorized
		}
		if err := r.desktopAuthority.VerifyDesktopCgroupBinding(ctx, binding, absolutePath); err != nil {
			return "", fmt.Errorf("%w: desktop manager verification failed: %v", ErrCgroupBindingNotAuthorized, err)
		}
	default:
		return "", ErrCgroupBindingNotAuthorized
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return absolutePath, nil
}

func (r *SQLiteBootstrapCgroupPathResolver) verifySystemdBinding(ctx context.Context, binding CgroupBinding) error {
	snapshot, err := r.systemdReader.ReadUnit(ctx, binding.ManagerUnit)
	if err != nil {
		return fmt.Errorf("%w: read systemd manager state: %v", ErrCgroupBindingNotAuthorized, err)
	}
	if snapshot.Name != binding.ManagerUnit || snapshot.ActiveState != "active" || !snapshot.Delegate ||
		!validAbsoluteCleanPath(snapshot.ControlGroup) {
		return ErrCgroupBindingNotAuthorized
	}
	available := make(map[string]struct{}, len(snapshot.DelegateControllers))
	for _, controller := range snapshot.DelegateControllers {
		available[controller] = struct{}{}
	}
	for _, controller := range requiredControllers {
		if _, ok := available[controller]; !ok {
			return ErrCgroupBindingNotAuthorized
		}
	}
	unitRelative := strings.TrimPrefix(path.Clean(snapshot.ControlGroup), "/")
	boundRelative := filepath.ToSlash(binding.RelativePath)
	if boundRelative == unitRelative || !strings.HasPrefix(boundRelative, strings.TrimSuffix(unitRelative, "/")+"/") {
		return ErrCgroupBindingNotAuthorized
	}
	return nil
}

var _ BootstrapCgroupPathResolver = (*SQLiteBootstrapCgroupPathResolver)(nil)
