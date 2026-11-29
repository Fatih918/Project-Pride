//go:build darwin

package runtimeattachment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
)

func TestDarwinProcessIdentityCaptureAndVerifyCurrentProcess(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	expected := hex.EncodeToString(digest[:])

	port := NewProcessIdentityPort()
	locator, err := port.Capture(context.Background(), NewPIDProcessHandle(int64(os.Getpid())), expected)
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

func TestDarwinProcessIdentityRejectsExecutableDigestMismatch(t *testing.T) {
	port := NewProcessIdentityPort()
	_, err := port.Capture(context.Background(), NewPIDProcessHandle(int64(os.Getpid())), "0000000000000000000000000000000000000000000000000000000000000000")
	if err == nil {
		t.Fatal("expected executable digest mismatch")
	}
}
