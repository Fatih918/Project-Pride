//go:build linux

package credentialtransport_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"pride-host/authorization"
	"pride-host/credentialkeys"
	"pride-host/credentialtransport"
	cryptographypb "pride-host/credentialtransport/gen/pride/cryptography/v1"
	"pride-host/identity"
	"pride-host/ipc"
	"pride-host/keystore"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const realProcessHelperEnv = "PRIDE_CREDENTIAL_PROCESS_HELPER_SOCKET"

var errDedicatedCgroupRequired = errors.New("test workload must run in a non-root cgroup")

// TestCredentialKeyServiceClientProcess is the child-process entry point. It
// deliberately uses only the public protobuf client, as a separately launched
// workload would. The parent test owns the Host service and peer registration.
func TestCredentialKeyServiceClientProcess(t *testing.T) {
	socket := os.Getenv(realProcessHelperEnv)
	if socket == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, "passthrough:///pride-host-credential-key",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithBlock(),
	)
	if err != nil { t.Fatalf("dial Host credential socket: %v", err) }
	defer conn.Close()

	client := cryptographypb.NewCredentialKeyServiceClient(conn)
	dek := bytes.Repeat([]byte{0x4d}, 32)
	const ref = "credential-real-process"
	wrapped, err := client.WrapCredentialDEK(ctx, &cryptographypb.WrapCredentialDEKRequest{
		RequestId: "real-process-wrap",
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: ref, EnvelopeVersion: credentialkeys.EnvelopeVersionV1,
		CipherSuite: cryptographypb.CredentialEnvelopeCipherSuite_CREDENTIAL_ENVELOPE_CIPHER_SUITE_AES_256_GCM,
		Dek: dek,
	})
	if err != nil { t.Fatalf("Host wrap from child process: %v", err) }
	unwrapped, err := client.UnwrapCredentialDEK(ctx, &cryptographypb.UnwrapCredentialDEKRequest{
		RequestId: "real-process-unwrap",
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: ref, EnvelopeVersion: credentialkeys.EnvelopeVersionV1,
		CipherSuite: cryptographypb.CredentialEnvelopeCipherSuite_CREDENTIAL_ENVELOPE_CIPHER_SUITE_AES_256_GCM,
		KeyId: wrapped.GetKeyId(), WrappingNonce: wrapped.GetWrappingNonce(), WrappedDek: wrapped.GetWrappedDek(),
	})
	if err != nil { t.Fatalf("Host unwrap from child process: %v", err) }
	if !bytes.Equal(unwrapped.GetDek(), dek) { t.Fatal("child-process DEK round trip mismatch") }
}

type registeringListener struct {
	net.Listener
	registry *identity.Registry
	authorizer *authorization.Authorizer
	registered chan error
}

func (l *registeringListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil { return nil, err }
	unixConn, ok := conn.(*net.UnixConn)
	if !ok { _ = conn.Close(); return nil, ipc.ErrUnsupportedPeer }
	evidence, err := ipc.CaptureUnixPeer(unixConn)
	if err != nil { _ = conn.Close(); return nil, err }
	if evidence.CgroupPath == "/" {
		_ = conn.Close()
		l.registered <- errDedicatedCgroupRequired
		return nil, errDedicatedCgroupRequired
	}
	id, err := identity.NewRegistrationID()
	if err == nil {
		reg := identity.Registration{
			ID: id, InstallationID: "real-process-installation", WorkloadID: "ai-module",
			PID: evidence.PID, UID: evidence.UID, GID: evidence.GID,
			BootID: evidence.BootID, ProcessGeneration: evidence.ProcessGeneration,
			ExecutableIdentity: evidence.ExecutableIdentity, ExecutableSHA256: evidence.ExecutableSHA256,
			CgroupPath: evidence.CgroupPath,
		}
		err = l.registry.Register(reg)
		if err == nil {
			err = l.authorizer.GrantCredentialRef(context.Background(), credentialkeys.Principal{
				RegistrationID: id, InstallationID: reg.InstallationID, WorkloadID: reg.WorkloadID,
			}, credentialkeys.PurposeAICredentialStorage, "credential-real-process")
		}
	}
	l.registered <- err
	if err != nil { _ = conn.Close(); return nil, err }
	return conn, nil
}

type realProcessKeyStore struct { material []byte }
func (s *realProcessKeyStore) Active(context.Context) (keystore.Key, error) {
	return keystore.Key{ID:"real-process-kek", Material:append([]byte(nil), s.material...)}, nil
}
func (s *realProcessKeyStore) Get(ctx context.Context, id string) (keystore.Key,error) {
	if id != "real-process-kek" { return keystore.Key{}, keystore.ErrKeyNotFound }
	return s.Active(ctx)
}
func (s *realProcessKeyStore) Rotate(ctx context.Context) (keystore.Key,error) { return s.Active(ctx) }

func TestCredentialKeyServiceAcrossRealProcessBoundary(t *testing.T) {
	dir, err := os.MkdirTemp("", "pride-real-process-")
	if err != nil { t.Fatal(err) }
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0710); err != nil { t.Fatal(err) }
	info, err := os.Stat(dir)
	if err != nil { t.Fatal(err) }
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok { t.Fatal("socket directory has no Linux ownership metadata") }
	socket := filepath.Join(dir, "credential.sock")
	base, err := ipc.ListenCredentialSocket(ipc.UnixSocketConfig{Path:socket, OwnerUID:stat.Uid, GroupGID:stat.Gid})
	if err != nil { t.Fatalf("listen Host socket: %v", err) }

	registry := identity.NewRegistry()
	authorizer := authorization.NewAuthorizer()
	wrappedListener := &registeringListener{Listener:base, registry:registry, authorizer:authorizer, registered:make(chan error,1)}
	keyService, err := credentialkeys.NewService(&realProcessKeyStore{material:bytes.Repeat([]byte{0x71},keystore.KeySize)}, authorizer)
	if err != nil { t.Fatal(err) }
	handler, err := credentialtransport.NewCredentialKeyServiceServer(keyService)
	if err != nil { t.Fatal(err) }
	server := grpc.NewServer(
		grpc.Creds(credentialtransport.NewUnixPeerCredentials()),
		grpc.UnaryInterceptor(credentialtransport.UnaryServerInterceptor(registry)),
		grpc.StreamInterceptor(credentialtransport.StreamServerInterceptor(registry)),
	)
	cryptographypb.RegisterCredentialKeyServiceServer(server, handler)
	serveDone := make(chan error,1)
	go func(){ serveDone <- server.Serve(wrappedListener) }()
	defer server.Stop()
	defer base.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCredentialKeyServiceClientProcess$")
	cmd.Env = append(os.Environ(), realProcessHelperEnv+"="+socket)
	output, runErr := cmd.CombinedOutput()
	select {
	case registrationErr := <-wrappedListener.registered:
		if errors.Is(registrationErr, errDedicatedCgroupRequired) { t.Skip("Host correctly rejects workload registration from the root cgroup") }
		if registrationErr != nil { t.Fatalf("register child process from kernel peer evidence: %v", registrationErr) }
	case <-ctx.Done():
		t.Fatalf("timed out waiting for child peer registration: %s", output)
	}
	if runErr != nil { t.Fatalf("child process failed: %v\n%s", runErr, output) }
}
