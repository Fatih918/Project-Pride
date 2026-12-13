package authorization

import (
	"context"
	"errors"
	"testing"

	"pride-host/credentialkeys"
)

func TestReplaceGrantsAtomicallyReplacesSnapshot(t *testing.T) {
	ctx := context.Background()
	a := NewAuthorizer()
	p := principal("registration-1", "installation-1", "ai-module")
	if err := a.GrantCredentialRef(ctx, p, credentialkeys.PurposeAICredentialStorage, "cred_old"); err != nil {
		t.Fatal(err)
	}

	snapshot := []Grant{
		{InstallationID: "installation-1", WorkloadID: "ai-module", Purpose: credentialkeys.PurposeAICredentialStorage, CredentialRef: "cred_new"},
		{InstallationID: "installation-2", WorkloadID: "worker", Purpose: credentialkeys.PurposeAICredentialStorage, CredentialRef: "cred_other"},
	}
	if err := a.ReplaceGrants(ctx, snapshot); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		p credentialkeys.Principal
		ref string
		allowed bool
	}{
		{"new snapshot grant", p, "cred_new", true},
		{"stale grant removed", p, "cred_old", false},
		{"other workload snapshot grant", principal("registration-2", "installation-2", "worker"), "cred_other", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := a.Authorize(ctx, tc.p, credentialkeys.PurposeAICredentialStorage, tc.ref)
			if tc.allowed && err != nil {
				t.Fatalf("expected authorization, got %v", err)
			}
			if !tc.allowed && !errors.Is(err, ErrNotAuthorized) {
				t.Fatalf("expected denial, got %v", err)
			}
		})
	}
}

func TestReplaceGrantsRejectsInvalidSnapshotWithoutChangingPolicy(t *testing.T) {
	ctx := context.Background()
	a := NewAuthorizer()
	p := principal("registration-1", "installation-1", "ai-module")
	if err := a.GrantCredentialRef(ctx, p, credentialkeys.PurposeAICredentialStorage, "cred_keep"); err != nil {
		t.Fatal(err)
	}

	invalid := []Grant{
		{InstallationID: "installation-1", WorkloadID: "ai-module", Purpose: credentialkeys.PurposeAICredentialStorage, CredentialRef: "cred_valid"},
		{InstallationID: "installation-1", WorkloadID: "ai-module", Purpose: 99, CredentialRef: "cred_invalid"},
	}
	if err := a.ReplaceGrants(ctx, invalid); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant, got %v", err)
	}
	if err := a.Authorize(ctx, p, credentialkeys.PurposeAICredentialStorage, "cred_keep"); err != nil {
		t.Fatalf("invalid snapshot changed existing policy: %v", err)
	}
	if err := a.Authorize(ctx, p, credentialkeys.PurposeAICredentialStorage, "cred_valid"); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("partial snapshot unexpectedly applied: %v", err)
	}
}

func TestReplaceGrantsRejectsDuplicateEntries(t *testing.T) {
	a := NewAuthorizer()
	grant := Grant{InstallationID: "installation-1", WorkloadID: "ai-module", Purpose: credentialkeys.PurposeAICredentialStorage, CredentialRef: "cred_1"}
	if err := a.ReplaceGrants(context.Background(), []Grant{grant, grant}); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected duplicate grant rejection, got %v", err)
	}
}

func TestReplaceGrantsEmptySnapshotClearsAllGrants(t *testing.T) {
	ctx := context.Background()
	a := NewAuthorizer()
	p := principal("registration-1", "installation-1", "ai-module")
	if err := a.GrantCredentialRef(ctx, p, credentialkeys.PurposeAICredentialStorage, "cred_1"); err != nil {
		t.Fatal(err)
	}
	if err := a.ReplaceGrants(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := a.Authorize(ctx, p, credentialkeys.PurposeAICredentialStorage, "cred_1"); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("empty snapshot did not clear grants: %v", err)
	}
}

func TestReplaceGrantsCanceledContextLeavesSnapshotUnchanged(t *testing.T) {
	ctx := context.Background()
	a := NewAuthorizer()
	p := principal("registration-1", "installation-1", "ai-module")
	if err := a.GrantCredentialRef(ctx, p, credentialkeys.PurposeAICredentialStorage, "cred_keep"); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := a.ReplaceGrants(canceled, []Grant{
		{InstallationID: "installation-1", WorkloadID: "ai-module", Purpose: credentialkeys.PurposeAICredentialStorage, CredentialRef: "cred_new"},
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
	if err := a.Authorize(ctx, p, credentialkeys.PurposeAICredentialStorage, "cred_keep"); err != nil {
		t.Fatalf("canceled replacement changed existing policy: %v", err)
	}
}
