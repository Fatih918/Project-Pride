package runtimeattachment

import "testing"

func TestProcessLocatorAcceptsMaximumWindowsProcessID(t *testing.T) {
	locator := ProcessLocator{
		PID:                1<<32 - 1,
		ProcessGeneration:  "1",
		OSIdentity:         "S-1-5-18",
		ExecutableIdentity: "1:1:0000000000000000000000000000000000000000000000000000000000000000",
	}
	if err := locator.Validate(true); err != nil {
		t.Fatalf("maximum Windows process ID should be valid: %v", err)
	}
}
