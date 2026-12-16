//go:build linux

package credentialtransport_test

import (
	"context"
	"bytes"
	"database/sql"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"pride-host/authorization"
	"pride-host/credentialkeys"
	"pride-host/credentiallifecycle"
	"pride-host/credentialledger"
	"pride-host/credentialtransport"
	cryptographypb "pride-host/credentialtransport/gen/pride/cryptography/v1"
	"pride-host/identity"
	"pride-host/ipc"
	"pride-host/keystore"

	"google.golang.org/grpc"
)

type encryptedPayloadProcessDeleter struct{}
func (encryptedPayloadProcessDeleter) DeleteCredential(context.Context, credentialledger.Key) error { return nil }

type sqliteEnvelopePayloadVerifier struct {
	databasePath string
	secret []byte
}
func (v sqliteEnvelopePayloadVerifier) VerifyCredential(ctx context.Context, key credentialledger.Key) error {
	db, err := sql.Open("sqlite", "file:"+v.databasePath+"?_pragma=busy_timeout(5000)")
	if err != nil { return err }
	defer db.Close()
	var payload []byte
	if err := db.QueryRowContext(ctx, "SELECT value FROM credentials WHERE ref=?", key.CredentialRef).Scan(&payload); err != nil { return err }
	if len(payload) < 8+42+1+48+16 || string(payload[:8]) != "PRIDECRD" {
		return errors.New("AI Module payload is missing or not an Envelope v1 record")
	}
	if len(v.secret) > 0 && bytes.Contains(payload, v.secret) {
		return errors.New("AI Module SQLite payload contains provider secret in plaintext")
	}
	return nil
}

type realPayloadProcessListener struct {
	net.Listener
	registry *identity.Registry
	registered chan error
}
func (l *realPayloadProcessListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil { return nil, err }
	unixConn, ok := conn.(*net.UnixConn)
	if !ok { _ = conn.Close(); return nil, ipc.ErrUnsupportedPeer }
	evidence, err := ipc.CaptureUnixPeer(unixConn)
	if err != nil { _ = conn.Close(); l.registered <- err; return nil, err }
	if evidence.CgroupPath == "/" {
		_ = conn.Close()
		err := errors.New("test process is in root cgroup")
		l.registered <- err
		return nil, err
	}
	id, err := identity.NewRegistrationID()
	if err == nil {
		err = l.registry.Register(identity.Registration{
			ID:id, InstallationID:"real-payload-installation", WorkloadID:"ai-module",
			PID:evidence.PID, UID:evidence.UID, GID:evidence.GID,
			BootID:evidence.BootID, ProcessGeneration:evidence.ProcessGeneration,
			ExecutableIdentity:evidence.ExecutableIdentity, ExecutableSHA256:evidence.ExecutableSHA256,
			CgroupPath:evidence.CgroupPath,
		})
	}
	l.registered <- err
	if err != nil { _ = conn.Close(); return nil, err }
	return conn, nil
}

func TestProductionProvisioningPersistsEncryptedPayloadAcrossProcessBoundary(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	repoRoot, err := filepath.Abs("../..")
	if err != nil { t.Fatal(err) }
	moduleDir := filepath.Join(repoRoot, "Modules", "AI_Module")
	if _, err := os.Stat(filepath.Join(moduleDir, "go.mod")); err != nil { t.Skipf("AI Module workspace unavailable: %v", err) }

	root := t.TempDir()
	socketDir := filepath.Join(root, "socket")
	if err := os.Mkdir(socketDir, 0o710); err != nil { t.Fatal(err) }
	dirInfo, err := os.Stat(socketDir)
	if err != nil { t.Fatal(err) }
	dirStat := dirInfo.Sys().(*syscall.Stat_t)
	socket := filepath.Join(socketDir, "host.sock")
	base, err := ipc.ListenCredentialSocket(ipc.UnixSocketConfig{Path:socket, OwnerUID:dirStat.Uid, GroupGID:dirStat.Gid})
	if err != nil { t.Fatalf("listen Host credential socket: %v", err) }
	defer base.Close()

	dbPath := filepath.Join(root, "ai-module.db")
	secret := []byte("cross-process-provider-secret")
	ledgerDir := filepath.Join(root, "host-ledger")
	if err := os.Mkdir(ledgerDir, 0o700); err != nil { t.Fatal(err) }
	ledger, err := credentialledger.OpenSQLite(filepath.Join(ledgerDir, "ownership.db"))
	if err != nil { t.Fatalf("open Host ownership ledger: %v", err) }
	defer ledger.Close()

	authorizer := authorization.NewAuthorizer()
	coordinator, err := credentiallifecycle.New(ledger, authorizer, encryptedPayloadProcessDeleter{}, sqliteEnvelopePayloadVerifier{databasePath:dbPath, secret:secret})
	if err != nil { t.Fatal(err) }
	keyDir := filepath.Join(root, "host-keys")
	if err := os.Mkdir(keyDir, 0o700); err != nil { t.Fatal(err) }
	keyStore, err := keystore.NewLinuxFileStore(keyDir, os.Getuid())
	if err != nil { t.Fatalf("open Host Linux KEK store: %v", err) }
	defer keyStore.Close()
	initial, err := keyStore.Rotate(ctx)
	if err != nil { t.Fatalf("initialize Host KEK: %v", err) }
	clear(initial.Material)
	keyService, err := credentialkeys.NewService(keyStore, authorizer)
	if err != nil { t.Fatal(err) }
	provisioning, err := credentialkeys.NewProvisioningService(keyStore, coordinator)
	if err != nil { t.Fatal(err) }
	handler, err := credentialtransport.NewCredentialKeyServiceServerWithLifecycle(keyService, provisioning, coordinator)
	if err != nil { t.Fatal(err) }

	registry := identity.NewRegistry()
	listener := &realPayloadProcessListener{Listener:base, registry:registry, registered:make(chan error,1)}
	server := grpc.NewServer(
		grpc.Creds(credentialtransport.NewUnixPeerCredentials()),
		grpc.UnaryInterceptor(credentialtransport.UnaryServerInterceptor(registry)),
		grpc.StreamInterceptor(credentialtransport.StreamServerInterceptor(registry)),
	)
	cryptographypb.RegisterCredentialKeyServiceServer(server, handler)
	go func(){ _ = server.Serve(listener) }()
	defer server.Stop()

	resultPath := filepath.Join(root, "result.ref")
	cmd := exec.CommandContext(ctx, "go", "test", "./integration", "-run", "^TestRealPayloadProvisioningProcessHelper$", "-count=1")
	cmd.Dir = moduleDir
	cmd.Env = append(os.Environ(),
		"PRIDE_REAL_PAYLOAD_PROCESS_HELPER=1",
		"PRIDE_REAL_PAYLOAD_HOST_SOCKET="+socket,
		"PRIDE_REAL_PAYLOAD_DB="+dbPath,
		"PRIDE_REAL_PAYLOAD_RESULT="+resultPath,
		"PRIDE_REAL_PAYLOAD_SECRET="+string(secret),
		"PRIDE_REAL_PAYLOAD_HOST_UID="+strconv.Itoa(os.Getuid()),
		"PRIDE_REAL_PAYLOAD_HOST_GID="+strconv.Itoa(os.Getgid()),
	)
	output, runErr := cmd.CombinedOutput()
	select {
	case registrationErr := <-listener.registered:
		if registrationErr != nil {
			if registrationErr.Error() == "test process is in root cgroup" { t.Skip("Host correctly rejects workloads in the root cgroup") }
			t.Fatalf("register child using kernel peer credentials: %v\n%s", registrationErr, output)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for child process registration: %s", output)
	}
	if runErr != nil { t.Fatalf("AI Module production provisioning helper failed: %v\n%s", runErr, output) }
	refBytes, err := os.ReadFile(resultPath)
	if err != nil { t.Fatalf("read child acceptance result: %v", err) }
	if len(refBytes) == 0 { t.Fatal("AI Module child returned an empty credential reference") }
}


func TestProductionHostProvisioningToProviderExecutionAcrossProcesses(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	repoRoot, err := filepath.Abs("../..")
	if err != nil { t.Fatal(err) }
	moduleDir := filepath.Join(repoRoot, "Modules", "AI_Module")
	if _, err := os.Stat(filepath.Join(moduleDir, "go.mod")); err != nil { t.Skipf("AI Module workspace unavailable: %v", err) }

	root := t.TempDir()
	socketDir := filepath.Join(root, "socket")
	if err := os.Mkdir(socketDir, 0o710); err != nil { t.Fatal(err) }
	dirInfo, err := os.Stat(socketDir)
	if err != nil { t.Fatal(err) }
	dirStat := dirInfo.Sys().(*syscall.Stat_t)
	socket := filepath.Join(socketDir, "host.sock")
	base, err := ipc.ListenCredentialSocket(ipc.UnixSocketConfig{Path:socket, OwnerUID:dirStat.Uid, GroupGID:dirStat.Gid})
	if err != nil { t.Fatalf("listen Host credential socket: %v", err) }
	defer base.Close()

	dbPath := filepath.Join(root, "ai-module.db")
	secret := []byte("cross-process-provider-execution-secret")
	ledgerDir := filepath.Join(root, "host-ledger")
	if err := os.Mkdir(ledgerDir, 0o700); err != nil { t.Fatal(err) }
	ledger, err := credentialledger.OpenSQLite(filepath.Join(ledgerDir, "ownership.db"))
	if err != nil { t.Fatalf("open Host ownership ledger: %v", err) }
	defer ledger.Close()
	authorizer := authorization.NewAuthorizer()
	coordinator, err := credentiallifecycle.New(ledger, authorizer, encryptedPayloadProcessDeleter{}, sqliteEnvelopePayloadVerifier{databasePath:dbPath, secret:secret})
	if err != nil { t.Fatal(err) }
	keyDir := filepath.Join(root, "host-keys")
	if err := os.Mkdir(keyDir, 0o700); err != nil { t.Fatal(err) }
	keyStore, err := keystore.NewLinuxFileStore(keyDir, os.Getuid())
	if err != nil { t.Fatalf("open Host Linux KEK store: %v", err) }
	defer keyStore.Close()
	initial, err := keyStore.Rotate(ctx)
	if err != nil { t.Fatalf("initialize Host KEK: %v", err) }
	clear(initial.Material)
	keyService, err := credentialkeys.NewService(keyStore, authorizer)
	if err != nil { t.Fatal(err) }
	provisioning, err := credentialkeys.NewProvisioningService(keyStore, coordinator)
	if err != nil { t.Fatal(err) }
	handler, err := credentialtransport.NewCredentialKeyServiceServerWithLifecycle(keyService, provisioning, coordinator)
	if err != nil { t.Fatal(err) }

	registry := identity.NewRegistry()
	listener := &realPayloadProcessListener{Listener:base, registry:registry, registered:make(chan error,1)}
	server := grpc.NewServer(
		grpc.Creds(credentialtransport.NewUnixPeerCredentials()),
		grpc.UnaryInterceptor(credentialtransport.UnaryServerInterceptor(registry)),
		grpc.StreamInterceptor(credentialtransport.StreamServerInterceptor(registry)),
	)
	cryptographypb.RegisterCredentialKeyServiceServer(server, handler)
	go func(){ _ = server.Serve(listener) }()
	defer server.Stop()

	resultPath := filepath.Join(root, "execution.ref")
	cmd := exec.CommandContext(ctx, "go", "test", "./integration", "-run", "^TestRealProcessHostProvisioningToProviderExecutionHelper$", "-count=1")
	cmd.Dir = moduleDir
	cmd.Env = append(os.Environ(),
		"PRIDE_REAL_EXECUTION_PROCESS_HELPER=1",
		"PRIDE_REAL_PAYLOAD_HOST_SOCKET="+socket,
		"PRIDE_REAL_PAYLOAD_DB="+dbPath,
		"PRIDE_REAL_PAYLOAD_RESULT="+resultPath,
		"PRIDE_REAL_PAYLOAD_SECRET="+string(secret),
		"PRIDE_REAL_PAYLOAD_HOST_UID="+strconv.Itoa(os.Getuid()),
		"PRIDE_REAL_PAYLOAD_HOST_GID="+strconv.Itoa(os.Getgid()),
	)
	output, runErr := cmd.CombinedOutput()
	select {
	case registrationErr := <-listener.registered:
		if registrationErr != nil {
			if registrationErr.Error() == "test process is in root cgroup" { t.Skip("Host correctly rejects workloads in the root cgroup") }
			t.Fatalf("register child using kernel peer credentials: %v\\n%s", registrationErr, output)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for child process registration: %s", output)
	}
	if runErr != nil { t.Fatalf("AI Module management-to-provider execution failed: %v\\n%s", runErr, output) }
	ref, err := os.ReadFile(resultPath)
	if err != nil { t.Fatalf("read child execution result: %v", err) }
	if len(ref)==0 { t.Fatal("AI Module child returned an empty credential reference") }
}
