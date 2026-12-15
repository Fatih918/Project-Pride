package credentialtransport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"pride-host/authorization"
	"pride-host/credentialkeys"
	"pride-host/credentialledger"
	"pride-host/credentiallifecycle"
	"pride-host/keystore"
	cryptographypb "pride-host/credentialtransport/gen/pride/cryptography/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type provisioningTestDeleter struct {
	calls int
	keys  []credentialledger.Key
}

func (d *provisioningTestDeleter) DeleteCredential(_ context.Context, key credentialledger.Key) error {
	d.calls++
	d.keys = append(d.keys, key)
	return nil
}

type provisioningTestVerifier struct {
	err error
	calls int
	key credentialledger.Key
}

func (v *provisioningTestVerifier) VerifyCredential(ctx context.Context, key credentialledger.Key) error {
	v.calls++
	v.key = key
	if err := ctx.Err(); err != nil {
		return err
	}
	return v.err
}

type provisioningRPCFixture struct {
	server *CredentialKeyServiceServer
	ledger *credentialledger.SQLiteStore
	verifier *provisioningTestVerifier
	deleter *provisioningTestDeleter
}

func newProvisioningRPCFixture(t *testing.T) *provisioningRPCFixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ledger, err := credentialledger.OpenSQLite(filepath.Join(dir, "credentials.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ledger.Close() })

	authorizer := authorization.NewAuthorizer()
	verifier := &provisioningTestVerifier{}
	deleter := &provisioningTestDeleter{}
	coordinator, err := credentiallifecycle.New(ledger, authorizer, deleter, verifier)
	if err != nil {
		t.Fatal(err)
	}
	keyStore := &memoryKeyStore{key: make([]byte, keystore.KeySize)}
	base, err := credentialkeys.NewService(keyStore, allowAllAuthorizer{})
	if err != nil {
		t.Fatal(err)
	}
	provisioning, err := credentialkeys.NewProvisioningService(keyStore, coordinator)
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewCredentialKeyServiceServerWithLifecycle(base, provisioning, coordinator)
	if err != nil {
		t.Fatal(err)
	}
	return &provisioningRPCFixture{server: server, ledger: ledger, verifier: verifier, deleter: deleter}
}

func TestBeginCredentialProvisioningRPCUsesAuthenticatedWorkload(t *testing.T) {
	f := newProvisioningRPCFixture(t)
	response, err := f.server.BeginCredentialProvisioning(testPrincipalContext(), &cryptographypb.BeginCredentialProvisioningRequest{
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		TtlSeconds: 60,
		RequestId: "test-begin-request",
		RequestId: "test-begin-request",
	})
	if err != nil {
		t.Fatal(err)
	}
	if response.GetCredentialRef() == "" || response.GetProvisioningHandle() == "" || response.GetExpiresAtUnixMs() <= 0 {
		t.Fatalf("incomplete provisioning response: %+v", response)
	}
	key := credentialledger.Key{
		InstallationID: "installation-test",
		WorkloadID: "ai-module",
		Purpose: credentialkeys.PurposeAICredentialStorage,
		CredentialRef: response.GetCredentialRef(),
	}
	record, err := f.ledger.Get(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != credentialledger.StatePending {
		t.Fatalf("ownership state = %q, want pending", record.State)
	}
}

func TestBeginCredentialProvisioningRPCReplaysStableReferenceAndRotatesHandle(t *testing.T) {
	f:=newProvisioningRPCFixture(t)
	req:=&cryptographypb.BeginCredentialProvisioningRequest{
		Purpose:cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		TtlSeconds:60,
		RequestId:"stable-client-request-001",
	}
	first,err:=f.server.BeginCredentialProvisioning(testPrincipalContext(),req)
	if err!=nil{t.Fatal(err)}
	second,err:=f.server.BeginCredentialProvisioning(testPrincipalContext(),req)
	if err!=nil{t.Fatal(err)}
	if first.GetCredentialRef()!=second.GetCredentialRef(){t.Fatalf("reference changed across retry: %q != %q",first.GetCredentialRef(),second.GetCredentialRef())}
	if first.GetProvisioningHandle()==second.GetProvisioningHandle(){t.Fatal("replayed Begin did not rotate one-time handle")}
	key:=credentialledger.Key{InstallationID:"installation-test",WorkloadID:"ai-module",Purpose:credentialkeys.PurposeAICredentialStorage,CredentialRef:first.GetCredentialRef()}
	record,err:=f.ledger.Get(context.Background(),key)
	if err!=nil{t.Fatal(err)}
	if record.State!=credentialledger.StatePending{t.Fatalf("state=%q, want pending",record.State)}
	// Only the latest handle remains valid after replay.
	if _,err:=f.server.ActivateCredentialProvisioning(testPrincipalContext(),&cryptographypb.ActivateCredentialProvisioningRequest{
		Purpose:req.GetPurpose(),CredentialRef:first.GetCredentialRef(),ProvisioningHandle:first.GetProvisioningHandle(),
	});status.Code(err)!=codes.FailedPrecondition{t.Fatalf("superseded handle status=%v, want FailedPrecondition",status.Code(err))}
	f.verifier.err=nil
	if _,err:=f.server.ActivateCredentialProvisioning(testPrincipalContext(),&cryptographypb.ActivateCredentialProvisioningRequest{
		Purpose:req.GetPurpose(),CredentialRef:second.GetCredentialRef(),ProvisioningHandle:second.GetProvisioningHandle(),
	});err!=nil{t.Fatalf("latest handle activation failed: %v",err)}
}

func TestBeginCredentialProvisioningRPCRejectsUnauthenticatedAndInvalidTTL(t *testing.T) {
	f := newProvisioningRPCFixture(t)
	request := &cryptographypb.BeginCredentialProvisioningRequest{
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		TtlSeconds: 60,
		RequestId: "test-begin-request",
		RequestId: "test-begin-request",
	}
	if _, err := f.server.BeginCredentialProvisioning(context.Background(), request); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unauthenticated status = %v, want Unauthenticated", status.Code(err))
	}
	request.TtlSeconds = uint32(credentialledger.MaxProvisioningAttemptTTL.Seconds() + 1)
	if _, err := f.server.BeginCredentialProvisioning(testPrincipalContext(), request); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("oversized TTL status = %v, want InvalidArgument", status.Code(err))
	}
}

func TestActivateCredentialProvisioningRPCVerifiesPayloadBeforeActivation(t *testing.T) {
	f := newProvisioningRPCFixture(t)
	begin, err := f.server.BeginCredentialProvisioning(testPrincipalContext(), &cryptographypb.BeginCredentialProvisioningRequest{
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		TtlSeconds: 60,
		RequestId: "test-begin-request",
		RequestId: "test-begin-request",
	})
	if err != nil {
		t.Fatal(err)
	}
	request := &cryptographypb.ActivateCredentialProvisioningRequest{
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: begin.GetCredentialRef(),
		ProvisioningHandle: begin.GetProvisioningHandle(),
	}
	f.verifier.err = errors.New("payload missing")
	if _, err := f.server.ActivateCredentialProvisioning(testPrincipalContext(), request); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("missing payload status = %v, want FailedPrecondition", status.Code(err))
	}
	key := credentialledger.Key{
		InstallationID: "installation-test",
		WorkloadID: "ai-module",
		Purpose: credentialkeys.PurposeAICredentialStorage,
		CredentialRef: begin.GetCredentialRef(),
	}
	record, err := f.ledger.Get(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != credentialledger.StatePending {
		t.Fatalf("failed verification changed ownership state to %q", record.State)
	}

	f.verifier.err = nil
	if _, err := f.server.ActivateCredentialProvisioning(testPrincipalContext(), request); err != nil {
		t.Fatal(err)
	}
	record, err = f.ledger.Get(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != credentialledger.StateActive {
		t.Fatalf("ownership state = %q, want active", record.State)
	}
	if f.verifier.calls != 2 || f.verifier.key != key {
		t.Fatalf("verifier calls/key = %d/%+v, want 2/%+v", f.verifier.calls, f.verifier.key, key)
	}
}

func TestActivateCredentialProvisioningRPCRejectsWrongWorkloadAndHandle(t *testing.T) {
	f := newProvisioningRPCFixture(t)
	begin, err := f.server.BeginCredentialProvisioning(testPrincipalContext(), &cryptographypb.BeginCredentialProvisioningRequest{
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		TtlSeconds: 60,
		RequestId: "test-begin-request",
		RequestId: "test-begin-request",
	})
	if err != nil {
		t.Fatal(err)
	}
	request := &cryptographypb.ActivateCredentialProvisioningRequest{
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: begin.GetCredentialRef(),
		ProvisioningHandle: "not-the-issued-handle",
	}
	if _, err := f.server.ActivateCredentialProvisioning(testPrincipalContext(), request); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("wrong handle status = %v, want FailedPrecondition", status.Code(err))
	}
}


func TestRevokeCredentialRPCWithdrawsOwnershipAndDeletesPayload(t *testing.T) {
	f := newProvisioningRPCFixture(t)
	begin, err := f.server.BeginCredentialProvisioning(testPrincipalContext(), &cryptographypb.BeginCredentialProvisioningRequest{
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		TtlSeconds: 60,
		RequestId: "test-begin-request",
		RequestId: "test-begin-request",
	})
	if err != nil {
		t.Fatal(err)
	}
	key := credentialledger.Key{
		InstallationID: "installation-test",
		WorkloadID: "ai-module",
		Purpose: credentialkeys.PurposeAICredentialStorage,
		CredentialRef: begin.GetCredentialRef(),
	}
	if _, err := f.server.RevokeCredential(testPrincipalContext(), &cryptographypb.RevokeCredentialRequest{
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: begin.GetCredentialRef(),
	}); err != nil {
		t.Fatal(err)
	}
	record, err := f.ledger.Get(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != credentialledger.StateRevoked {
		t.Fatalf("ownership state = %q, want revoked", record.State)
	}
	if f.deleter.calls != 1 || len(f.deleter.keys) != 1 || f.deleter.keys[0] != key {
		t.Fatalf("payload deletion calls/keys = %d/%+v, want one deletion for %+v", f.deleter.calls, f.deleter.keys, key)
	}
	// Repeated revoke is safe and does not resurrect ownership.
	if _, err := f.server.RevokeCredential(testPrincipalContext(), &cryptographypb.RevokeCredentialRequest{
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: begin.GetCredentialRef(),
	}); err != nil {
		t.Fatalf("idempotent revoke failed: %v", err)
	}
	if f.deleter.calls != 1 {
		t.Fatalf("idempotent revoke repeated payload deletion %d times", f.deleter.calls)
	}
}

func TestRevokeCredentialRPCRequiresAuthenticatedOwner(t *testing.T) {
	f := newProvisioningRPCFixture(t)
	if _, err := f.server.RevokeCredential(context.Background(), &cryptographypb.RevokeCredentialRequest{
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: "cred_not_owned",
	}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unauthenticated revoke status = %v, want Unauthenticated", status.Code(err))
	}
	if _, err := f.server.RevokeCredential(testPrincipalContext(), &cryptographypb.RevokeCredentialRequest{
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: "cred_not_owned",
	}); status.Code(err) != codes.NotFound {
		t.Fatalf("unknown credential status = %v, want NotFound", status.Code(err))
	}
}


func TestGetCredentialProvisioningStatusRPCIsOwnerScoped(t *testing.T) {
	f := newProvisioningRPCFixture(t)
	begin, err := f.server.BeginCredentialProvisioning(testPrincipalContext(), &cryptographypb.BeginCredentialProvisioningRequest{Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE, TtlSeconds: 60,
		RequestId: "test-begin-request", RequestId: "test-begin-request"})
	if err != nil { t.Fatal(err) }
	request := &cryptographypb.GetCredentialProvisioningStatusRequest{Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE, CredentialRef: begin.GetCredentialRef()}
	response, err := f.server.GetCredentialProvisioningStatus(testPrincipalContext(), request)
	if err != nil { t.Fatal(err) }
	if response.GetState() != cryptographypb.CredentialProvisioningState_CREDENTIAL_PROVISIONING_STATE_PENDING { t.Fatalf("state = %v, want pending", response.GetState()) }
	if _, err := f.server.GetCredentialProvisioningStatus(context.Background(), request); status.Code(err) != codes.Unauthenticated { t.Fatalf("unauthenticated status = %v, want Unauthenticated", status.Code(err)) }
	foreign := context.WithValue(context.Background(), principalContextKey{}, credentialkeys.Principal{RegistrationID:"11111111111111111111111111111111", InstallationID:"installation-test", WorkloadID:"another-workload"})
	if _, err := f.server.GetCredentialProvisioningStatus(foreign, request); status.Code(err) != codes.NotFound { t.Fatalf("foreign workload status = %v, want NotFound", status.Code(err)) }
}

func TestGetCredentialProvisioningStatusRPCRejectsInvalidRequest(t *testing.T) {
	f := newProvisioningRPCFixture(t)
	if _, err := f.server.GetCredentialProvisioningStatus(testPrincipalContext(), nil); status.Code(err) != codes.InvalidArgument { t.Fatalf("nil request status = %v, want InvalidArgument", status.Code(err)) }
}
