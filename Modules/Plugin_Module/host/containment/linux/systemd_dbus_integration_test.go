//go:build linux

package linux

import (
	"context"
	"os"
	"path"
	"testing"
	"time"
)

// TestSystemdDBusUnitReaderLiveSystemBus is an opt-in integration test for a
// Linux host with a real system bus and systemd manager. It is intentionally
// read-only and requires the caller to name a unit that is safe to inspect.
func TestSystemdDBusUnitReaderLiveSystemBus(t *testing.T) {
	if os.Getenv("PRIDE_SYSTEMD_INTEGRATION") != "1" {
		t.Skip("set PRIDE_SYSTEMD_INTEGRATION=1 to enable live systemd integration tests")
	}

	unitName := os.Getenv("PRIDE_SYSTEMD_TEST_UNIT")
	if !validSystemdServiceName(unitName) {
		t.Fatal("PRIDE_SYSTEMD_TEST_UNIT must name an exact .service unit")
	}

	// A privileged Host must not be redirected to an attacker-controlled bus
	// through an inherited environment variable.
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path=/tmp/pride-untrusted-system-bus")

	reader, err := NewSystemdDBusUnitReader()
	if err != nil {
		t.Fatalf("connect to the conventional system bus: %v", err)
	}
	t.Cleanup(func() {
		if err := reader.Close(); err != nil {
			t.Errorf("close systemd D-Bus reader: %v", err)
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	snapshot, err := reader.ReadUnit(ctx, unitName)
	if err != nil {
		t.Fatalf("read live systemd unit %q: %v", unitName, err)
	}
	if snapshot.Name != unitName {
		t.Fatalf("unit identity = %q, want %q", snapshot.Name, unitName)
	}
	if snapshot.ActiveState == "" {
		t.Fatal("systemd returned an empty ActiveState")
	}
	if snapshot.ActiveState == "active" {
		if !validAbsoluteCleanPath(snapshot.ControlGroup) {
			t.Fatalf("active unit ControlGroup = %q, want clean absolute path", snapshot.ControlGroup)
		}
	} else if snapshot.ControlGroup != "" && (!path.IsAbs(snapshot.ControlGroup) || path.Clean(snapshot.ControlGroup) != snapshot.ControlGroup) {
		t.Fatalf("inactive unit ControlGroup = %q, want empty or clean absolute path", snapshot.ControlGroup)
	}
}
