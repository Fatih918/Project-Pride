package integration

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"pride-ai-module/credential"
)

const realPayloadProcessHelperEnv = "PRIDE_REAL_PAYLOAD_PROCESS_HELPER"

func TestRealPayloadProvisioningProcessHelper(t *testing.T) {
	if os.Getenv(realPayloadProcessHelperEnv) != "1" { return }
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	uid, gid, err := parseHostPeerIDs()
	if err != nil { t.Fatal(err) }
	provider, err := credential.NewHostKeyProvider(ctx, credential.HostKeyProviderConfig{
		UnixSocketPath: os.Getenv("PRIDE_REAL_PAYLOAD_HOST_SOCKET"),
		ExpectedHostUID: &uid,
		ExpectedHostGID: &gid,
	})
	if err != nil { t.Fatalf("create production HostKeyProvider: %v", err) }
	defer provider.Close()

	dsn := "file:" + os.Getenv("PRIDE_REAL_PAYLOAD_DB")
	raw, err := credential.NewSQLiteStore(ctx, dsn)
	if err != nil { t.Fatalf("open AI Module SQLite payload store: %v", err) }
	defer raw.Close()
	journal, err := credential.NewSQLiteProvisioningJournal(ctx, dsn)
	if err != nil { t.Fatalf("open AI Module provisioning journal: %v", err) }
	defer journal.Close()

	encryptor, err := credential.NewEnvelopeV1Encryptor(provider)
	if err != nil { t.Fatalf("create production Envelope v1 encryptor: %v", err) }
	encrypted := credential.NewEnvelopeEncryptedStore(raw, encryptor)
	provisioner, err := credential.NewCredentialProvisioningServiceWithJournal(provider, encrypted, journal, time.Minute)
	if err != nil { t.Fatalf("create production credential provisioner: %v", err) }

	secret := []byte(os.Getenv("PRIDE_REAL_PAYLOAD_SECRET"))
	if len(secret) == 0 { t.Fatal("test secret is missing") }
	ref, err := provisioner.Create(ctx, secret)
	if err != nil { t.Fatalf("provision encrypted credential through Host: %v", err) }
	stored, err := raw.Get(ctx, ref)
	if err != nil { t.Fatalf("read persisted SQLite payload: %v", err) }
	if bytes.Contains(stored.Value, secret) { t.Fatal("SQLite payload contains provider secret in plaintext") }
	if _, err := credential.ParseCredentialEnvelopeV1(stored.Value); err != nil {
		t.Fatalf("SQLite payload is not a valid Envelope v1: %v", err)
	}
	incomplete, err := journal.Incomplete(ctx)
	if err != nil || len(incomplete) != 0 { t.Fatalf("successful provisioning left journal entries: %v (%v)", incomplete, err) }

	resolver := credential.NewResolver(credential.NewService(encrypted))
	resolved, err := resolver.Resolve(ctx, ref)
	if err != nil { t.Fatalf("resolve encrypted payload through production Resolver: %v", err) }
	defer clear(resolved)
	if !bytes.Equal(resolved, secret) { t.Fatal("resolved provider secret differs from original") }
	if err := os.WriteFile(os.Getenv("PRIDE_REAL_PAYLOAD_RESULT"), []byte(ref), 0o600); err != nil {
		t.Fatalf("write acceptance result: %v", err)
	}
}

func parseHostPeerIDs() (uint32, uint32, error) {
	var uid, gid uint32
	if _, err := fmt.Sscan(os.Getenv("PRIDE_REAL_PAYLOAD_HOST_UID"), &uid); err != nil { return 0, 0, err }
	if _, err := fmt.Sscan(os.Getenv("PRIDE_REAL_PAYLOAD_HOST_GID"), &gid); err != nil { return 0, 0, err }
	return uid, gid, nil
}
