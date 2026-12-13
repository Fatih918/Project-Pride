package authorization

import (
	"context"
	"errors"
	"testing"

	"pride-host/credentialkeys"
)

func principal(registration, installation, workload string) credentialkeys.Principal {
	return credentialkeys.Principal{RegistrationID: registration, InstallationID: installation, WorkloadID: workload}
}

func TestAuthorizeRequiresExactInstallationWorkloadAndCredentialGrant(t *testing.T) {
	ctx := context.Background()
	a := NewAuthorizer()
	owner := principal("registration-1", "installation-1", "ai-module")
	if err := a.GrantCredentialRef(ctx, owner, credentialkeys.PurposeAICredentialStorage, "cred_123"); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		principal credentialkeys.Principal
		purpose   uint32
		ref       string
		allowed   bool
	}{
		{"exact grant", owner, credentialkeys.PurposeAICredentialStorage, "cred_123", true},
		// A fresh process registration for the same logical workload retains
		// the explicitly granted resource access.
		{"new process registration", principal("registration-2", "installation-1", "ai-module"), credentialkeys.PurposeAICredentialStorage, "cred_123", true},
		{"other installation", principal("registration-3", "installation-2", "ai-module"), credentialkeys.PurposeAICredentialStorage, "cred_123", false},
		{"other workload", principal("registration-4", "installation-1", "other-module"), credentialkeys.PurposeAICredentialStorage, "cred_123", false},
		{"other credential", owner, credentialkeys.PurposeAICredentialStorage, "cred_456", false},
		{"unsupported purpose", owner, 99, "cred_123", false},
		{"missing registration", principal("", "installation-1", "ai-module"), credentialkeys.PurposeAICredentialStorage, "cred_123", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := a.Authorize(ctx, tc.principal, tc.purpose, tc.ref)
			if tc.allowed && err != nil {
				t.Fatalf("expected authorization, got %v", err)
			}
			if !tc.allowed && !errors.Is(err, ErrNotAuthorized) {
				t.Fatalf("expected ErrNotAuthorized, got %v", err)
			}
		})
	}
}

func TestRevokeCredentialGrantImmediatelyDeniesAccess(t *testing.T) {
	ctx := context.Background()
	a := NewAuthorizer()
	p := principal("registration-1", "installation-1", "ai-module")
	if err := a.GrantCredentialRef(ctx, p, credentialkeys.PurposeAICredentialStorage, "cred_123"); err != nil {
		t.Fatal(err)
	}
	if err := a.RevokeCredentialRef(ctx, p, credentialkeys.PurposeAICredentialStorage, "cred_123"); err != nil {
		t.Fatal(err)
	}
	if err := a.Authorize(ctx, p, credentialkeys.PurposeAICredentialStorage, "cred_123"); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("expected revoked grant to be denied, got %v", err)
	}
	// Revocation is intentionally idempotent.
	if err := a.RevokeCredentialRef(ctx, p, credentialkeys.PurposeAICredentialStorage, "cred_123"); err != nil {
		t.Fatalf("second revocation failed: %v", err)
	}
}

func TestGrantRejectsInvalidInputsAndUnsupportedPurpose(t *testing.T) {
	a := NewAuthorizer()
	p := principal("registration-1", "installation-1", "ai-module")
	tests := []struct {
		name    string
		p       credentialkeys.Principal
		purpose uint32
		ref     string
	}{
		{"empty principal", credentialkeys.Principal{}, credentialkeys.PurposeAICredentialStorage, "cred_1"},
		{"unsupported purpose", p, 99, "cred_1"},
		{"empty reference", p, credentialkeys.PurposeAICredentialStorage, ""},
		{"whitespace reference", p, credentialkeys.PurposeAICredentialStorage, " cred_1"},
		{"nul reference", p, credentialkeys.PurposeAICredentialStorage, "cred_1\x00"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := a.GrantCredentialRef(context.Background(), tc.p, tc.purpose, tc.ref); !errors.Is(err, ErrInvalidGrant) {
				t.Fatalf("expected ErrInvalidGrant, got %v", err)
			}
		})
	}
}

func TestCanceledContextDoesNotChangeOrAuthorizeGrant(t *testing.T) {
	a := NewAuthorizer()
	p := principal("registration-1", "installation-1", "ai-module")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.GrantCredentialRef(ctx, p, credentialkeys.PurposeAICredentialStorage, "cred_1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("grant error=%v", err)
	}
	if err := a.Authorize(ctx, p, credentialkeys.PurposeAICredentialStorage, "cred_1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("authorize error=%v", err)
	}
	if err := a.Authorize(context.Background(), p, credentialkeys.PurposeAICredentialStorage, "cred_1"); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("canceled grant unexpectedly persisted: %v", err)
	}
}

func TestConcurrentGrantAndAuthorization(t *testing.T) {
	a := NewAuthorizer()
	p := principal("registration-1", "installation-1", "ai-module")
	const ref = "cred_concurrent"
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			_ = a.GrantCredentialRef(context.Background(), p, credentialkeys.PurposeAICredentialStorage, ref)
			_ = a.RevokeCredentialRef(context.Background(), p, credentialkeys.PurposeAICredentialStorage, ref)
		}
	}()
	for i := 0; i < 100; i++ {
		err := a.Authorize(context.Background(), p, credentialkeys.PurposeAICredentialStorage, ref)
		if err != nil && !errors.Is(err, ErrNotAuthorized) {
			t.Fatal(err)
		}
	}
	<-done
}
