//go:build linux

// Package linux provides read-only discovery of Linux cgroup v2 capabilities.
// Discovery is diagnostic only and must never authorize Plugin activation.
package linux

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"runtime"
	"strings"
)

type DeploymentMode string

const (
	DeploymentSystemdService DeploymentMode = "systemd-service"
	DeploymentDesktop        DeploymentMode = "desktop"
)

type EvidenceState string

const (
	EvidenceAvailable   EvidenceState = "available"
	EvidenceUnavailable EvidenceState = "unavailable"
	EvidenceUnknown     EvidenceState = "unknown"
)

type Evidence struct {
	State  EvidenceState
	Detail string
}

type Report struct {
	DeploymentMode       DeploymentMode
	KernelRelease        Evidence
	CgroupV2             Evidence
	CgroupPath           Evidence
	Controllers          map[string]Evidence
	CgroupKill           Evidence
	Delegation           Evidence
	ManagerCleanup       Evidence
	Architecture         string
	DiscoveryOnly        bool
	ActivationAuthorized bool
}

var ErrInvalidDeploymentMode = errors.New("invalid Linux Host deployment mode")

var requiredControllers = []string{"cpu", "memory", "pids", "io"}

// DiscoverHost performs read-only discovery against the current Linux host.
// The caller must supply the deployment mode from trusted Host composition;
// this value must never come from Plugin metadata or a runtime request.
func DiscoverHost(ctx context.Context, mode DeploymentMode) (Report, error) {
	return Discover(ctx, os.DirFS("/"), mode)
}

// Discover performs read-only discovery using the supplied filesystem. It is
// exported to make parsing and capability reporting deterministic in tests.
// It does not create cgroups, change ownership, write control files, launch
// processes, or authorize runtime activation.
func Discover(ctx context.Context, filesystem fs.FS, mode DeploymentMode) (Report, error) {
	if ctx == nil || filesystem == nil {
		return Report{}, errors.New("Linux containment discovery requires context and filesystem")
	}
	if mode != DeploymentSystemdService && mode != DeploymentDesktop {
		return Report{}, ErrInvalidDeploymentMode
	}

	report := Report{
		DeploymentMode:       mode,
		Controllers:          make(map[string]Evidence, len(requiredControllers)),
		Architecture:         runtime.GOARCH,
		DiscoveryOnly:        true,
		ActivationAuthorized: false,
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}

	kernel, err := readTrimmed(filesystem, "proc/sys/kernel/osrelease")
	if err != nil {
		report.KernelRelease = Evidence{State: EvidenceUnknown, Detail: "cannot read kernel release: " + err.Error()}
	} else {
		report.KernelRelease = Evidence{State: EvidenceAvailable, Detail: kernel}
	}

	mountInfo, err := fs.ReadFile(filesystem, "proc/self/mountinfo")
	if err != nil {
		report.CgroupV2 = Evidence{State: EvidenceUnknown, Detail: "cannot read mountinfo: " + err.Error()}
		report.CgroupPath = Evidence{State: EvidenceUnknown, Detail: "cgroup mount location is unknown"}
		setControllers(report.Controllers, Evidence{State: EvidenceUnknown, Detail: "cgroup v2 mount is unknown"})
		report.CgroupKill = Evidence{State: EvidenceUnknown, Detail: "cgroup v2 mount is unknown"}
		setDeploymentUnknowns(&report)
		return report, nil
	}

	mount, found, parseErr := findCgroup2Mount(string(mountInfo))
	if parseErr != nil {
		report.CgroupV2 = Evidence{State: EvidenceUnknown, Detail: parseErr.Error()}
	} else if !found {
		report.CgroupV2 = Evidence{State: EvidenceUnavailable, Detail: "no cgroup2 mount was found"}
	} else {
		report.CgroupV2 = Evidence{State: EvidenceAvailable, Detail: "cgroup2 mount found at " + mount.mountPoint}
	}

	if !found || parseErr != nil {
		report.CgroupPath = Evidence{State: EvidenceUnknown, Detail: "cannot resolve the process cgroup without a usable cgroup2 mount"}
		setControllers(report.Controllers, Evidence{State: EvidenceUnknown, Detail: "cgroup2 hierarchy is unavailable or unknown"})
		report.CgroupKill = Evidence{State: EvidenceUnknown, Detail: "cgroup2 hierarchy is unavailable or unknown"}
		setDeploymentUnknowns(&report)
		return report, nil
	}

	cgroupData, err := fs.ReadFile(filesystem, "proc/self/cgroup")
	if err != nil {
		report.CgroupPath = Evidence{State: EvidenceUnknown, Detail: "cannot read process cgroup membership: " + err.Error()}
		setControllers(report.Controllers, Evidence{State: EvidenceUnknown, Detail: "process cgroup path is unknown"})
		report.CgroupKill = Evidence{State: EvidenceUnknown, Detail: "process cgroup path is unknown"}
		setDeploymentUnknowns(&report)
		return report, nil
	}
	cgroupName, err := unifiedCgroupPath(string(cgroupData))
	if err != nil {
		report.CgroupPath = Evidence{State: EvidenceUnknown, Detail: err.Error()}
		setControllers(report.Controllers, Evidence{State: EvidenceUnknown, Detail: "process cgroup path is unknown"})
		report.CgroupKill = Evidence{State: EvidenceUnknown, Detail: "process cgroup path is unknown"}
		setDeploymentUnknowns(&report)
		return report, nil
	}
	resolved, err := resolveCgroupDirectory(mount, cgroupName)
	if err != nil {
		report.CgroupPath = Evidence{State: EvidenceUnknown, Detail: err.Error()}
		setControllers(report.Controllers, Evidence{State: EvidenceUnknown, Detail: "process cgroup path cannot be resolved safely"})
		report.CgroupKill = Evidence{State: EvidenceUnknown, Detail: "process cgroup path cannot be resolved safely"}
		setDeploymentUnknowns(&report)
		return report, nil
	}
	report.CgroupPath = Evidence{State: EvidenceAvailable, Detail: resolved}

	controllers, err := readTrimmed(filesystem, strings.TrimPrefix(path.Join(resolved, "cgroup.controllers"), "/"))
	if err != nil {
		setControllers(report.Controllers, Evidence{State: EvidenceUnknown, Detail: "cannot read cgroup.controllers: " + err.Error()})
	} else {
		available := make(map[string]bool)
		for _, controller := range strings.Fields(controllers) {
			available[controller] = true
		}
		for _, controller := range requiredControllers {
			if available[controller] {
				report.Controllers[controller] = Evidence{State: EvidenceAvailable, Detail: "listed in cgroup.controllers"}
			} else {
				report.Controllers[controller] = Evidence{State: EvidenceUnavailable, Detail: "not listed in cgroup.controllers at the Host process cgroup"}
			}
		}
	}

	if _, err := fs.Stat(filesystem, strings.TrimPrefix(path.Join(resolved, "cgroup.kill"), "/")); err == nil {
		report.CgroupKill = Evidence{State: EvidenceAvailable, Detail: "cgroup.kill exists at the Host process cgroup"}
	} else if errors.Is(err, fs.ErrNotExist) {
		report.CgroupKill = Evidence{State: EvidenceUnavailable, Detail: "cgroup.kill does not exist at the Host process cgroup"}
	} else {
		report.CgroupKill = Evidence{State: EvidenceUnknown, Detail: "cannot inspect cgroup.kill: " + err.Error()}
	}

	// Read-only discovery cannot prove writable delegation, nested ownership,
	// pre-execution placement, or owner-death cleanup. These remain unknown.
	setDeploymentUnknowns(&report)
	return report, nil
}

func setDeploymentUnknowns(report *Report) {
	report.Delegation = Evidence{State: EvidenceUnknown, Detail: "read-only discovery cannot prove delegated write authority, controller ownership, or nested cgroup isolation"}
	report.ManagerCleanup = Evidence{State: EvidenceUnknown, Detail: "independent manager/broker cleanup after Host death requires a separate lifecycle verification"}
}

func setControllers(target map[string]Evidence, evidence Evidence) {
	for _, controller := range requiredControllers {
		target[controller] = evidence
	}
}

func readTrimmed(filesystem fs.FS, name string) (string, error) {
	data, err := fs.ReadFile(filesystem, name)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

type cgroupMount struct {
	root       string
	mountPoint string
}

func findCgroup2Mount(contents string) (cgroupMount, bool, error) {
	for _, line := range strings.Split(contents, "\n") {
		separator := strings.Index(line, " - ")
		if separator < 0 {
			continue
		}
		left := strings.Fields(line[:separator])
		right := strings.Fields(line[separator+3:])
		if len(left) < 5 || len(right) < 1 || right[0] != "cgroup2" {
			continue
		}
		root, err := unescapeMountField(left[3])
		if err != nil {
			return cgroupMount{}, false, err
		}
		mountPoint, err := unescapeMountField(left[4])
		if err != nil {
			return cgroupMount{}, false, err
		}
		if !path.IsAbs(root) || !path.IsAbs(mountPoint) {
			return cgroupMount{}, false, errors.New("cgroup2 mount contains a non-absolute root or mount point")
		}
		return cgroupMount{root: path.Clean(root), mountPoint: path.Clean(mountPoint)}, true, nil
	}
	return cgroupMount{}, false, nil
}

func unescapeMountField(value string) (string, error) {
	replacer := strings.NewReplacer("\\040", " ", "\\011", "\t", "\\012", "\n", "\\134", "\\")
	return replacer.Replace(value), nil
}

func unifiedCgroupPath(contents string) (string, error) {
	for _, line := range strings.Split(contents, "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) == 3 && parts[0] == "0" && parts[1] == "" {
			if !path.IsAbs(parts[2]) || path.Clean(parts[2]) != parts[2] {
				return "", errors.New("unified cgroup membership path is not clean and absolute")
			}
			return parts[2], nil
		}
	}
	return "", errors.New("unified cgroup v2 membership entry was not found")
}

func resolveCgroupDirectory(mount cgroupMount, processPath string) (string, error) {
	relative := ""
	switch {
	case mount.root == "/":
		relative = strings.TrimPrefix(processPath, "/")
	case processPath == mount.root:
		relative = ""
	case strings.HasPrefix(processPath, strings.TrimSuffix(mount.root, "/")+"/"):
		relative = strings.TrimPrefix(processPath, strings.TrimSuffix(mount.root, "/")+"/")
	default:
		return "", fmt.Errorf("process cgroup %q is outside cgroup2 mount root %q", processPath, mount.root)
	}
	resolved := path.Clean(path.Join(mount.mountPoint, relative))
	if resolved != mount.mountPoint && !strings.HasPrefix(resolved, strings.TrimSuffix(mount.mountPoint, "/")+"/") {
		return "", errors.New("resolved cgroup path escapes the cgroup2 mount point")
	}
	return resolved, nil
}
