//go:build linux

package linux

import (
	"context"
	"testing"
	"testing/fstest"
)

func testFilesystem() fstest.MapFS {
	return fstest.MapFS{
		"proc/sys/kernel/osrelease": {Data: []byte("6.12.0-test\n")},
		"proc/self/mountinfo":       {Data: []byte("29 23 0:26 / /sys/fs/cgroup rw,nosuid,nodev,noexec,relatime - cgroup2 cgroup rw\n")},
		"proc/self/cgroup":          {Data: []byte("0::/user.slice/pride-host.service\n")},
		"sys/fs/cgroup/user.slice/pride-host.service/cgroup.controllers": {Data: []byte("cpu memory pids io\n")},
		"sys/fs/cgroup/user.slice/pride-host.service/cgroup.kill":        {Data: []byte{}},
	}
}

func TestDiscoverReportsReadOnlyEvidenceAndNeverAuthorizes(t *testing.T) {
	report, err := Discover(context.Background(), testFilesystem(), DeploymentSystemdService)
	if err != nil {
		t.Fatal(err)
	}
	if !report.DiscoveryOnly || report.ActivationAuthorized {
		t.Fatalf("discovery must never authorize activation: %+v", report)
	}
	if report.CgroupV2.State != EvidenceAvailable {
		t.Fatalf("cgroup v2 state = %q", report.CgroupV2.State)
	}
	if report.CgroupPath.Detail != "/sys/fs/cgroup/user.slice/pride-host.service" {
		t.Fatalf("resolved cgroup path = %q", report.CgroupPath.Detail)
	}
	for _, name := range requiredControllers {
		if report.Controllers[name].State != EvidenceAvailable {
			t.Fatalf("controller %q = %+v", name, report.Controllers[name])
		}
	}
	if report.CgroupKill.State != EvidenceAvailable {
		t.Fatalf("cgroup.kill = %+v", report.CgroupKill)
	}
	if report.Delegation.State != EvidenceUnknown || report.ManagerCleanup.State != EvidenceUnknown {
		t.Fatalf("read-only probe must not claim delegation or cleanup: %+v", report)
	}
}

func TestDiscoverKeepsMissingEvidenceDistinctFromUnknown(t *testing.T) {
	filesystem := testFilesystem()
	delete(filesystem, "sys/fs/cgroup/user.slice/pride-host.service/cgroup.kill")
	filesystem["sys/fs/cgroup/user.slice/pride-host.service/cgroup.controllers"] = &fstest.MapFile{Data: []byte("cpu memory\n")}

	report, err := Discover(context.Background(), filesystem, DeploymentDesktop)
	if err != nil {
		t.Fatal(err)
	}
	if report.CgroupKill.State != EvidenceUnavailable {
		t.Fatalf("missing cgroup.kill state = %q, want unavailable", report.CgroupKill.State)
	}
	if report.Controllers["pids"].State != EvidenceUnavailable || report.Controllers["io"].State != EvidenceUnavailable {
		t.Fatalf("missing controllers were not reported unavailable: %+v", report.Controllers)
	}
	if report.Delegation.State != EvidenceUnknown {
		t.Fatalf("delegation state = %q, want unknown", report.Delegation.State)
	}
}

func TestDiscoverDoesNotInferDeploymentModeFromCgroupName(t *testing.T) {
	report, err := Discover(context.Background(), testFilesystem(), DeploymentDesktop)
	if err != nil {
		t.Fatal(err)
	}
	if report.DeploymentMode != DeploymentDesktop {
		t.Fatalf("deployment mode = %q, want caller-supplied trusted mode", report.DeploymentMode)
	}
}

func TestDiscoverRejectsInvalidDeploymentMode(t *testing.T) {
	if _, err := Discover(context.Background(), testFilesystem(), DeploymentMode("plugin-selected")); err != ErrInvalidDeploymentMode {
		t.Fatalf("invalid mode error = %v", err)
	}
}

func TestDiscoverReportsUnknownWhenProcEvidenceCannotBeRead(t *testing.T) {
	report, err := Discover(context.Background(), fstest.MapFS{}, DeploymentDesktop)
	if err != nil {
		t.Fatal(err)
	}
	if report.CgroupV2.State != EvidenceUnknown || report.CgroupPath.State != EvidenceUnknown {
		t.Fatalf("missing proc evidence should be unknown: %+v", report)
	}
	if report.ActivationAuthorized {
		t.Fatal("incomplete discovery authorized activation")
	}
}
