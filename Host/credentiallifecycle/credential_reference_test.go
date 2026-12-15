package credentiallifecycle

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"pride-host/credentialkeys"
	"pride-host/credentialledger"
)

func TestBeginCredentialProvisioningIssuesHostReference(t *testing.T) {
	f := newFixture(t)
	session, err := f.coordinator.BeginCredentialProvisioning(
		context.Background(),
		f.key.InstallationID,
		f.key.WorkloadID,
		credentialkeys.PurposeAICredentialStorage,
		time.Minute,
	)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(session.Key.CredentialRef, credentialReferencePrefix) {
		t.Fatalf("reference %q does not use Host credential prefix", session.Key.CredentialRef)
	}
	rawRef := strings.TrimPrefix(session.Key.CredentialRef, credentialReferencePrefix)
	decoded, err := hex.DecodeString(rawRef)
	if err != nil || len(decoded) != credentialReferenceRandomBytes {
		t.Fatalf("reference does not contain %d bytes of hex entropy: %q, %v", credentialReferenceRandomBytes, rawRef, err)
	}
	clear(decoded)
	if session.Handle == "" || !session.ExpiresAt.After(time.Now()) {
		t.Fatalf("invalid provisioning session: %+v", session)
	}
	record, err := f.ledger.Get(context.Background(), session.Key)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != credentialledger.StatePending {
		t.Fatalf("record state = %q, want pending", record.State)
	}
	if err := f.coordinator.validateProvisioningAttempt(context.Background(), session.Key, session.Handle); err != nil {
		t.Fatalf("Host-issued handle is not valid for returned key: %v", err)
	}
}

func TestBeginCredentialProvisioningGeneratesDistinctReferences(t *testing.T) {
	f := newFixture(t)
	first, err := f.coordinator.BeginCredentialProvisioning(
		context.Background(), f.key.InstallationID, f.key.WorkloadID, f.key.Purpose, time.Minute,
	)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.coordinator.BeginCredentialProvisioning(
		context.Background(), f.key.InstallationID, f.key.WorkloadID, f.key.Purpose, time.Minute,
	)
	if err != nil {
		t.Fatal(err)
	}
	if first.Key.CredentialRef == second.Key.CredentialRef {
		t.Fatal("Host generated the same credential reference twice")
	}
}

func TestBeginCredentialProvisioningRejectsInvalidInputs(t *testing.T) {
	f := newFixture(t)
	tests := []struct {
		name           string
		ctx            context.Context
		installationID string
		workloadID     string
		purpose        uint32
		ttl            time.Duration
	}{
		{name: "nil context", installationID: "installation-1", workloadID: "ai-module", purpose: f.key.Purpose, ttl: time.Minute},
		{name: "empty installation", ctx: context.Background(), workloadID: "ai-module", purpose: f.key.Purpose, ttl: time.Minute},
		{name: "empty workload", ctx: context.Background(), installationID: "installation-1", purpose: f.key.Purpose, ttl: time.Minute},
		{name: "unsupported purpose", ctx: context.Background(), installationID: "installation-1", workloadID: "ai-module", purpose: 99, ttl: time.Minute},
		{name: "invalid ttl", ctx: context.Background(), installationID: "installation-1", workloadID: "ai-module", purpose: f.key.Purpose},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := f.coordinator.BeginCredentialProvisioning(test.ctx, test.installationID, test.workloadID, test.purpose, test.ttl)
			if !errors.Is(err, ErrInvalidRequest) && !errors.Is(err, ErrInvalidProvisioningTTL) {
				t.Fatalf("error = %v, want invalid request or TTL", err)
			}
		})
	}
}


func TestBeginCredentialProvisioningIdempotentReturnsSameReference(t *testing.T) {
	f:=newCredentialReferenceFixture(t)
	first,err:=f.coordinator.BeginCredentialProvisioningIdempotent(context.Background(),"installation-test","ai-module",credentialkeys.PurposeAICredentialStorage,time.Minute,"stable-request-001")
	if err!=nil{t.Fatal(err)}
	second,err:=f.coordinator.BeginCredentialProvisioningIdempotent(context.Background(),"installation-test","ai-module",credentialkeys.PurposeAICredentialStorage,time.Minute,"stable-request-001")
	if err!=nil{t.Fatal(err)}
	if first.Key.CredentialRef!=second.Key.CredentialRef{t.Fatalf("reference changed across retries: %q != %q",first.Key.CredentialRef,second.Key.CredentialRef)}
	if first.Handle==second.Handle || second.Handle==""{t.Fatal("idempotent retry did not rotate the one-time handle")}
	if first.ExpiresAt!=second.ExpiresAt{t.Fatalf("retry changed expiry: %v != %v",first.ExpiresAt,second.ExpiresAt)}
}
