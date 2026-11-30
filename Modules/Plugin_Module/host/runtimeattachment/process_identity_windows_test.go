//go:build windows

package runtimeattachment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
)

func currentExecutableSHA256(t *testing.T) string {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func TestWindowsProcessIdentityCaptureAndVerifyCurrentProcess(t *testing.T) {
	port := NewProcessIdentityPort()
	locator, err := port.Capture(context.Background(), NewPIDProcessHandle(int64(os.Getpid())), currentExecutableSHA256(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := locator.Validate(true); err != nil {
		t.Fatalf("captured locator is invalid: %v", err)
	}

	presence, err := port.Verify(context.Background(), locator)
	if err != nil {
		t.Fatal(err)
	}
	if presence != ProcessPresent {
		t.Fatalf("presence = %q, want %q", presence, ProcessPresent)
	}
}

func TestWindowsProcessIdentityRejectsExecutableDigestMismatch(t *testing.T) {
	port := NewProcessIdentityPort()
	_, err := port.Capture(
		context.Background(),
		NewPIDProcessHandle(int64(os.Getpid())),
		"0000000000000000000000000000000000000000000000000000000000000000",
	)
	if err == nil {
		t.Fatal("expected executable digest mismatch")
	}
}

func TestWindowsProcessIdentityTreatsReusedPIDAsAbsent(t *testing.T) {
	port := NewProcessIdentityPort()
	locator := ProcessLocator{
		PID:                int64(os.Getpid()),
		ProcessGeneration:  "1",
		OSIdentity:         "S-1-5-18",
		ExecutableIdentity: "1:1:0000000000000000000000000000000000000000000000000000000000000000",
	}
	presence, err := port.Verify(context.Background(), locator)
	if err != nil {
		t.Fatal(err)
	}
	if presence != ProcessAbsent {
		t.Fatalf("presence = %q, want %q", presence, ProcessAbsent)
	}
}
