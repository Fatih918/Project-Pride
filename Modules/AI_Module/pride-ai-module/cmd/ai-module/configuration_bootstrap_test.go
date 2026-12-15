package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"pride-ai-module/configuration"
	"pride-ai-module/credential"
)

type bootstrapHostStub struct {
	beginCalls int
	activateCalls int
	revokeCalls int
	ref string
	handle string
	revokeErr error
}

func (h *bootstrapHostStub) BeginCredentialProvisioning(_ context.Context, _ time.Duration, _ string) (credential.CredentialProvisioningSession, error) {
	h.beginCalls++
	return credential.CredentialProvisioningSession{
		CredentialRef: h.ref,
		State: credential.CredentialProvisioningPending,
		Handle: h.handle,
		ExpiresAt: time.Now().Add(time.Minute),
	}, nil
}

func (h *bootstrapHostStub) ActivateCredentialProvisioning(_ context.Context, ref, handle string) error {
	h.activateCalls++
	if ref != h.ref || handle != h.handle {
		return errors.New("activation used a different provisioning session")
	}
	return nil
}

func (h *bootstrapHostStub) RevokeCredential(_ context.Context, ref string) error {
	h.revokeCalls++
	if ref != h.ref {
		return errors.New("revocation used a different credential reference")
	}
	return h.revokeErr
}

type bootstrapPayloadWriterStub struct {
	calls int
	ref string
	secret []byte
	storage *credential.SQLiteStore
}

func (w *bootstrapPayloadWriterStub) CreateForProvisioning(ctx context.Context, ref string, secret, _ []byte, _, _ string) error {
	w.calls++
	w.ref = ref
	w.secret = append([]byte(nil), secret...)
	// The production encrypted store persists into the same SQLite database
	// used by ConfigurationStore. The test writer stores an opaque marker;
	// encryption behavior is covered by credential package tests.
	return w.storage.SetIfAbsent(ctx, credential.Credential{Ref: ref, Value: []byte("test-encrypted-payload")})
}

func TestFirstRunBootstrapUsesHostProvisioningBeforePersistingConfiguration(t *testing.T) {
	ctx := context.Background()
	t.Setenv("PRIDE_AI_IMPLEMENTATION", "gemini")
	t.Setenv("GEMINI_API_KEY", "test-provider-secret")
	t.Setenv("PRIDE_AI_GEMINI_MODEL", "test-model")

	dsn := "file:" + t.TempDir() + "/bootstrap.db"
	configurations, err := configuration.NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer configurations.Close()

	credentialStore, err := credential.NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer credentialStore.Close()

	host := &bootstrapHostStub{ref: "cred_host_bootstrap", handle: "one-time-handle"}
	payloadWriter := &bootstrapPayloadWriterStub{storage: credentialStore}
	resolver := credential.NewService(credentialStore)
	journal, err := credential.NewSQLiteProvisioningJournal(ctx, dsn)
	if err != nil { t.Fatal(err) }
	defer journal.Close()
	service, provisioner, err := newConfigurationManagementServiceWithJournal(configurations, resolver, host, payloadWriter, journal)
	if err != nil {
		t.Fatalf("compose Host-backed configuration service: %v", err)
	}
	cleanup := bootstrapCredentialCleanupFor(provisioner, resolver)

	if err := ensureInitialAIConfiguration(ctx, configurations, service, cleanup); err != nil {
		t.Fatalf("first-run bootstrap: %v", err)
	}

	active, err := configurations.GetActive(ctx)
	if err != nil {
		t.Fatalf("resolve active configuration: %v", err)
	}
	if active.ImplementationRef != "gemini" || active.CredentialRef != host.ref {
		t.Fatalf("active configuration = %#v; want Gemini with Host-issued credential ref %q", active, host.ref)
	}
	if host.beginCalls != 1 || payloadWriter.calls != 1 || host.activateCalls != 1 {
		t.Fatalf("provisioning sequence calls: Begin=%d Persist=%d Activate=%d; want 1 each", host.beginCalls, payloadWriter.calls, host.activateCalls)
	}
	if payloadWriter.ref != host.ref || string(payloadWriter.secret) != "test-provider-secret" {
		t.Fatalf("payload writer received ref/secret %q/%q", payloadWriter.ref, payloadWriter.secret)
	}
}

func TestHostBackedConfigurationCompositionFailsWithoutPayloadWriter(t *testing.T) {
	host := &bootstrapHostStub{ref: "cred_host_bootstrap", handle: "one-time-handle"}
	_, _, err := newConfigurationManagementService(
		configuration.NewMemoryStore(),
		credential.NewService(credential.NewMemoryStore()),
		host,
		nil,
	)
	if err == nil {
		t.Fatal("Host-backed composition accepted a nil provisioning payload writer")
	}
}

func TestExplicitLegacyCompositionKeepsLegacyCredentialService(t *testing.T) {
	resolver := credential.NewService(credential.NewMemoryStore())
	service, provisioner, err := newConfigurationManagementService(
		configuration.NewMemoryStore(),
		resolver,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("legacy compatibility composition: %v", err)
	}
	if service == nil || provisioner != nil {
		t.Fatalf("legacy composition returned service/provisioner = %v/%v", service != nil, provisioner != nil)
	}
}
