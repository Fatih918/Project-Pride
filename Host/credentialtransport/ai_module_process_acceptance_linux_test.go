//go:build linux

package credentialtransport_test

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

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

type processPayloadDeleter struct{}
func (processPayloadDeleter) DeleteCredential(context.Context, credentialledger.Key) error { return nil }

type processPayloadVerifier struct{ marker string }
func (v processPayloadVerifier) VerifyCredential(_ context.Context, key credentialledger.Key) error {
	data, err := os.ReadFile(v.marker)
	if err != nil { return err }
	if string(data) != key.CredentialRef { return errors.New("payload marker does not match Host-issued credential reference") }
	return nil
}

type provisioningProcessListener struct {
	net.Listener
	registry *identity.Registry
	registered chan error
}
func (l *provisioningProcessListener) Accept() (net.Conn, error) {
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
			ID:id, InstallationID:"cross-process-installation", WorkloadID:"ai-module",
			PID:evidence.PID, UID:evidence.UID, GID:evidence.GID,
			BootID:evidence.BootID, ProcessGeneration:evidence.ProcessGeneration,
			ExecutableIdentity:evidence.ExecutableIdentity, ExecutableSHA256:evidence.ExecutableSHA256,
			CgroupPath:evidence.CgroupPath,
		})
	}
	l.registered <- err
	if err != nil { _ = conn.Close(); return nil, err }
	return conn,nil
}

func TestProductionHostKeyProviderProvisioningAcrossModulesAndProcesses(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	repoRoot, err := filepath.Abs("../..")
	if err != nil { t.Fatal(err) }
	moduleDir := filepath.Join(repoRoot, "Modules", "AI_Module")
	if _, err := os.Stat(filepath.Join(moduleDir, "go.mod")); err != nil { t.Skipf("AI Module workspace is not present in this checkout: %v", err) }

	socketDir := t.TempDir()
	if err := os.Chmod(socketDir, 0o710); err != nil { t.Fatal(err) }
	dirInfo, err := os.Stat(socketDir)
	if err != nil { t.Fatal(err) }
	dirStat, ok := dirInfo.Sys().(*syscall.Stat_t)
	if !ok { t.Fatal("socket directory has no Linux ownership metadata") }
	socket := filepath.Join(socketDir, "credential.sock")
	base, err := ipc.ListenCredentialSocket(ipc.UnixSocketConfig{Path:socket, OwnerUID:dirStat.Uid, GroupGID:dirStat.Gid})
	if err != nil { t.Fatalf("listen Host credential socket: %v", err) }

	markerDir := t.TempDir()
	marker := filepath.Join(markerDir, "payload.persisted")
	ledgerDir := t.TempDir()
	if err := os.Chmod(ledgerDir, 0o700); err != nil { t.Fatal(err) }
	ledger, err := credentialledger.OpenSQLite(filepath.Join(ledgerDir, "ownership.db"))
	if err != nil { t.Fatal(err) }
	defer ledger.Close()
	authorizer := authorization.NewAuthorizer()
	coordinator, err := credentiallifecycle.New(ledger, authorizer, processPayloadDeleter{}, processPayloadVerifier{marker:marker})
	if err != nil { t.Fatal(err) }
	keyDir := t.TempDir()
	if err := os.Chmod(keyDir, 0o700); err != nil { t.Fatal(err) }
	keyStore, err := keystore.NewLinuxFileStore(keyDir, os.Getuid())
	if err != nil { t.Fatalf("open Host-owned Linux KEK store: %v", err) }
	defer keyStore.Close()
	initialKey, err := keyStore.Rotate(ctx)
	if err != nil { t.Fatalf("initialize Host KEK: %v", err) }
	clear(initialKey.Material)
	keyService, err := credentialkeys.NewService(keyStore, authorizer)
	if err != nil { t.Fatal(err) }
	provisioning, err := credentialkeys.NewProvisioningService(keyStore, coordinator)
	if err != nil { t.Fatal(err) }
	handler, err := credentialtransport.NewCredentialKeyServiceServerWithLifecycle(keyService, provisioning, coordinator)
	if err != nil { t.Fatal(err) }

	registry := identity.NewRegistry()
	listener := &provisioningProcessListener{Listener:base, registry:registry, registered:make(chan error,1)}
	server := grpc.NewServer(
		grpc.Creds(credentialtransport.NewUnixPeerCredentials()),
		grpc.UnaryInterceptor(credentialtransport.UnaryServerInterceptor(registry)),
		grpc.StreamInterceptor(credentialtransport.StreamServerInterceptor(registry)),
	)
	cryptographypb.RegisterCredentialKeyServiceServer(server, handler)
	go func(){ _ = server.Serve(listener) }()
	defer server.Stop()
	defer base.Close()

	cmd := exec.CommandContext(ctx, "go", "test", "./integration", "-run", "^TestHostKeyProviderProcessHelper$", "-count=1")
	cmd.Dir = moduleDir
	cmd.Env = append(os.Environ(),
		"PRIDE_HOST_KEY_PROVIDER_PROCESS_HELPER=1",
		"PRIDE_HOST_KEY_PROVIDER_SOCKET="+socket,
		"PRIDE_HOST_KEY_PROVIDER_PAYLOAD_MARKER="+marker,
		"PRIDE_HOST_KEY_PROVIDER_HOST_UID="+strconv.Itoa(os.Getuid()),
		"PRIDE_HOST_KEY_PROVIDER_HOST_GID="+strconv.Itoa(os.Getgid()),
	)
	output, runErr := cmd.CombinedOutput()
	select {
	case registrationErr := <-listener.registered:
		if registrationErr != nil {
			if registrationErr.Error() == "test process is in root cgroup" { t.Skip("Host correctly requires a dedicated workload cgroup") }
			t.Fatalf("register AI Module child from kernel peer credentials: %v\n%s", registrationErr, output)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for AI Module process registration: %s", output)
	}
	if runErr != nil { t.Fatalf("AI Module production HostKeyProvider process failed: %v\n%s", runErr, output) }
}
