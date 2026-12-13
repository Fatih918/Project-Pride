package credentialtransport

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"pride-host/authorization"
	"pride-host/credentialkeys"
	"pride-host/credentialledger"
	"pride-host/credentiallifecycle"

	credentiallifecyclepb "pride-host/credentialtransport/gen/pride/credentials/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type lifecycleE2EServer struct {
	credentiallifecyclepb.UnimplementedCredentialLifecycleServiceServer
	mu                 sync.Mutex
	payloads           map[string]bool
	failDeletion       bool
	deleteCalls        int
	authWithdrawnAtRPC bool
	authorizer         *authorization.Authorizer
	principal          credentialkeys.Principal
}

func (s *lifecycleE2EServer) DeleteCredentialPayload(_ context.Context, req *credentiallifecyclepb.DeleteCredentialPayloadRequest) (*credentiallifecyclepb.DeleteCredentialPayloadResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleteCalls++
	if err := s.authorizer.Authorize(context.Background(), s.principal, credentialkeys.PurposeAICredentialStorage, req.GetCredentialRef()); errors.Is(err, authorization.ErrNotAuthorized) {
		s.authWithdrawnAtRPC = true
	} else {
		return nil, status.Error(codes.FailedPrecondition, "Host authorization was not withdrawn before payload deletion")
	}
	if s.failDeletion {
		return nil, status.Error(codes.Internal, "simulated Module storage failure")
	}
	delete(s.payloads, req.GetCredentialRef())
	return &credentiallifecyclepb.DeleteCredentialPayloadResponse{}, nil
}

// VerifyCredential implements the Host-side payload verification contract.
// The E2E server reports only whether the exact Module payload exists; it does
// not make or modify Host ownership decisions.
func (s *lifecycleE2EServer) VerifyCredential(ctx context.Context, key credentialledger.Key) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.payloads[key.CredentialRef] {
		return errors.New("credential payload not found")
	}
	return nil
}

func (s *lifecycleE2EServer) snapshot() (calls int, payloadPresent, authWithdrawn bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deleteCalls, s.payloads["cred_e2e_1"], s.authWithdrawnAtRPC
}

func (s *lifecycleE2EServer) setDeletionFailure(fail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failDeletion = fail
}

func (s *lifecycleE2EServer) setAuthorizer(authorizer *authorization.Authorizer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.authorizer = authorizer
	s.authWithdrawnAtRPC = false
}

func TestCredentialLifecycleEndToEndMTLSRevocationRecovery(t *testing.T) {
	const (
		hostSPIFFE   = "spiffe://pride.test/host/credential-lifecycle"
		moduleSPIFFE = "spiffe://pride.test/ai-module/credential-lifecycle"
	)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	principal := credentialkeys.Principal{RegistrationID: "registration-e2e", InstallationID: "installation-e2e", WorkloadID: "ai-module"}
	key := credentialledger.Key{InstallationID: principal.InstallationID, WorkloadID: principal.WorkloadID, Purpose: credentialkeys.PurposeAICredentialStorage, CredentialRef: "cred_e2e_1"}

	caCert, caKey, caPEM := makeTestCA(t)
	serverCertDER, serverKey := issueTestCertificate(t, caCert, caKey, moduleSPIFFE, []string{"localhost"}, x509.ExtKeyUsageServerAuth)
	hostCertDER, hostKey := issueTestCertificate(t, caCert, caKey, hostSPIFFE, nil, x509.ExtKeyUsageClientAuth)
	certDir := t.TempDir()
	serverCertFile := writeTestFile(t, certDir, "module.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverCertDER}))
	serverKeyFile := writeTestFile(t, certDir, "module.key", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: mustMarshalECKey(t, serverKey)}))
	hostCertFile := writeTestFile(t, certDir, "host.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: hostCertDER}))
	hostKeyFile := writeTestFile(t, certDir, "host.key", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: mustMarshalECKey(t, hostKey)}))
	caFile := writeTestFile(t, certDir, "ca.pem", caPEM)

	clientCAPool := x509.NewCertPool()
	clientCAPool.AddCert(caCert)
	serverTLS := &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{mustLoadPair(t, serverCertFile, serverKeyFile)},
		ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clientCAPool,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 { return errors.New("Host client certificate missing") }
			for _, uri := range state.PeerCertificates[0].URIs { if uri.String() == hostSPIFFE { return nil } }
			return errors.New("Host client SPIFFE identity mismatch")
		},
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Fatal(err) }
	defer listener.Close()

	authorizer := authorization.NewAuthorizer()
	module := &lifecycleE2EServer{payloads: map[string]bool{key.CredentialRef: true}, failDeletion: true, authorizer: authorizer, principal: principal}
	rpcServer := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)))
	credentiallifecyclepb.RegisterCredentialLifecycleServiceServer(rpcServer, module)
	go func() { _ = rpcServer.Serve(listener) }()
	defer rpcServer.Stop()

	client, err := NewLifecycleClient(ctx, LifecycleClientConfig{
		Address: listener.Addr().String(), ServerName: "localhost", ServerSPIFFEID: moduleSPIFFE, HostSPIFFEID: hostSPIFFE,
		ClientCertFile: hostCertFile, ClientKeyFile: hostKeyFile, ServerCAFile: caFile,
	})
	if err != nil { t.Fatalf("establish Host-to-Module mTLS client: %v", err) }
	defer client.Close()
	deleter, err := NewPayloadDeleter(client.client)
	if err != nil { t.Fatal(err) }

	dbDir := t.TempDir()
	if err := os.Chmod(dbDir, 0o700); err != nil { t.Fatal(err) }
	dbPath := filepath.Join(dbDir, "credential-ownership.db")
	ledger, err := credentialledger.OpenSQLite(dbPath)
	if err != nil { t.Fatal(err) }
	coordinator, err := credentiallifecycle.New(ledger, authorizer, deleter, module)
	if err != nil { t.Fatal(err) }
	session, err := coordinator.BeginProvisioning(ctx, key, time.Minute)
	if err != nil { t.Fatalf("begin credential provisioning: %v", err) }
	if err := coordinator.Activate(ctx, key, session.Handle); err != nil { t.Fatalf("activate credential ownership: %v", err) }
	if err := authorizer.Authorize(ctx, principal, key.Purpose, key.CredentialRef); err != nil { t.Fatalf("active credential was not authorized: %v", err) }

	// The failed remote deletion must leave a durable revoking tombstone while
	// authorization is already withdrawn before the Module receives the RPC.
	if err := coordinator.Revoke(ctx, key); err == nil { t.Fatal("expected simulated Module deletion failure") }
	if err := authorizer.Authorize(ctx, principal, key.Purpose, key.CredentialRef); !errors.Is(err, authorization.ErrNotAuthorized) {
		t.Fatalf("authorization remained available after failed revocation: %v", err)
	}
	record, err := ledger.Get(ctx, key)
	if err != nil { t.Fatal(err) }
	if record.State != credentialledger.StateRevoking { t.Fatalf("ledger state=%q, want revoking", record.State) }
	calls, payloadPresent, withdrawn := module.snapshot()
	if calls != 1 || !payloadPresent || !withdrawn { t.Fatalf("first deletion attempt: calls=%d payloadPresent=%t authWithdrawnAtRPC=%t", calls, payloadPresent, withdrawn) }

	// Simulate Host restart by reopening SQLite and rebuilding in-memory policy.
	if err := ledger.Close(); err != nil { t.Fatal(err) }
	reopenedLedger, err := credentialledger.OpenSQLite(dbPath)
	if err != nil { t.Fatal(err) }
	defer reopenedLedger.Close()
	restartedAuthorizer := authorization.NewAuthorizer()
	module.setAuthorizer(restartedAuthorizer)
	restartedCoordinator, err := credentiallifecycle.New(reopenedLedger, restartedAuthorizer, deleter, module)
	if err != nil { t.Fatal(err) }
	if err := restartedCoordinator.Reconcile(ctx); err == nil { t.Fatal("expected recovery to report the still-failing Module payload deletion") }
	if err := restartedAuthorizer.Authorize(ctx, principal, key.Purpose, key.CredentialRef); !errors.Is(err, authorization.ErrNotAuthorized) {
		t.Fatalf("reconciliation restored revoked credential authorization: %v", err)
	}
	record, err = reopenedLedger.Get(ctx, key)
	if err != nil { t.Fatal(err) }
	if record.State != credentialledger.StateRevoking || record.Revision != 3 {
		t.Fatalf("recovered ledger record=%+v, want revoking revision 3 while Module remains unavailable", record)
	}
	calls, payloadPresent, withdrawn = module.snapshot()
	if calls != 2 || !payloadPresent || !withdrawn { t.Fatalf("retry while Module fails: calls=%d payloadPresent=%t authWithdrawnAtRPC=%t", calls, payloadPresent, withdrawn) }

	// Once Module storage is available, another reconciliation completes the
	// idempotent cleanup and advances the durable tombstone to revoked.
	module.setDeletionFailure(false)
	if err := restartedCoordinator.Reconcile(ctx); err != nil { t.Fatalf("retry Module payload deletion: %v", err) }
	record, err = reopenedLedger.Get(ctx, key)
	if err != nil { t.Fatal(err) }
	if record.State != credentialledger.StateRevoked || record.Revision != 4 {
		t.Fatalf("ledger record after successful retry=%+v, want revoked revision 4", record)
	}
	calls, payloadPresent, withdrawn = module.snapshot()
	if calls != 3 || payloadPresent || !withdrawn { t.Fatalf("recovered deletion: calls=%d payloadPresent=%t authWithdrawnAtRPC=%t", calls, payloadPresent, withdrawn) }
}
