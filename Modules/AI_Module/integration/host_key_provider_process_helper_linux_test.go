package integration

import (
	"bytes"
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"pride-ai-module/credential"
)

const hostKeyProviderHelperEnv = "PRIDE_HOST_KEY_PROVIDER_PROCESS_HELPER"

func TestHostKeyProviderProcessHelper(t *testing.T) {
	if os.Getenv(hostKeyProviderHelperEnv) != "1" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	uid, err := strconv.ParseUint(os.Getenv("PRIDE_HOST_KEY_PROVIDER_HOST_UID"), 10, 32)
	if err != nil { t.Fatalf("parse Host UID: %v", err) }
	gid, err := strconv.ParseUint(os.Getenv("PRIDE_HOST_KEY_PROVIDER_HOST_GID"), 10, 32)
	if err != nil { t.Fatalf("parse Host GID: %v", err) }
	provider, err := credential.NewHostKeyProvider(ctx, credential.HostKeyProviderConfig{
		UnixSocketPath: os.Getenv("PRIDE_HOST_KEY_PROVIDER_SOCKET"),
		ExpectedHostUID: uint32Pointer(uint32(uid)),
		ExpectedHostGID: uint32Pointer(uint32(gid)),
	})
	if err != nil { t.Fatalf("construct production HostKeyProvider: %v", err) }
	defer provider.Close()

	session, err := provider.BeginCredentialProvisioning(ctx, time.Minute, "cross-process-request-001")
	if err != nil { t.Fatalf("Host Begin provisioning: %v", err) }
	if session.CredentialRef == "" || session.Handle == "" || session.State != credential.CredentialProvisioningPending {
		t.Fatalf("invalid Host provisioning session: %+v", session)
	}
	dek := bytes.Repeat([]byte{0x5c}, 32)
	wrapped, err := provider.WrapProvisioningDEK(ctx, session.CredentialRef, dek, session.Handle, "cross-process-wrap-001")
	if err != nil { t.Fatalf("Host provisioning DEK wrap: %v", err) }
	if wrapped.KeyID == "" || len(wrapped.Nonce) != 12 || len(wrapped.Ciphertext) != 48 {
		t.Fatalf("invalid wrapped DEK response: key=%q nonce=%d ciphertext=%d", wrapped.KeyID, len(wrapped.Nonce), len(wrapped.Ciphertext))
	}
	// The Host verifier observes this durable-payload marker before activation.
	if err := os.WriteFile(os.Getenv("PRIDE_HOST_KEY_PROVIDER_PAYLOAD_MARKER"), []byte(session.CredentialRef), 0o600); err != nil {
		t.Fatalf("persist payload acceptance marker: %v", err)
	}
	if err := provider.ActivateCredentialProvisioning(ctx, session.CredentialRef, session.Handle); err != nil {
		t.Fatalf("Host activation: %v", err)
	}
	plain, err := provider.UnwrapDEK(ctx, session.CredentialRef, wrapped.KeyID, wrapped.Nonce, wrapped.Ciphertext)
	if err != nil { t.Fatalf("Host unwrap after activation: %v", err) }
	defer clear(plain)
	if !bytes.Equal(plain, dek) { t.Fatal("production HostKeyProvider DEK round-trip mismatch") }
	state, err := provider.GetCredentialProvisioningStatus(ctx, session.CredentialRef)
	if err != nil { t.Fatalf("query Host provisioning status: %v", err) }
	if state != credential.CredentialProvisioningActive { t.Fatalf("Host state=%q, want active", state) }
}

func uint32Pointer(v uint32) *uint32 { return &v }
