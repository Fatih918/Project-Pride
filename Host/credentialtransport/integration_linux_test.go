//go:build linux

package credentialtransport_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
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
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/codes"
)

type integrationKeyStore struct {
	material []byte
}

func (s *integrationKeyStore) Active(context.Context) (keystore.Key, error) {
	return keystore.Key{ID: "integration-kek-1", Material: append([]byte(nil), s.material...)}, nil
}

func (s *integrationKeyStore) Get(ctx context.Context, id string) (keystore.Key, error) {
	if id != "integration-kek-1" {
		return keystore.Key{}, keystore.ErrKeyNotFound
	}
	return s.Active(ctx)
}

func (s *integrationKeyStore) Rotate(ctx context.Context) (keystore.Key, error) {
	return s.Active(ctx)
}

func TestCredentialKeyServiceOverAuthenticatedUnixSocket(t *testing.T) {
	socketDir, err := os.MkdirTemp("", "pride-ipc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(socketDir)
	if err := os.Chmod(socketDir, 0710); err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Stat(socketDir)
	if err != nil {
		t.Fatal(err)
	}
	dirStat, ok := dirInfo.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("socket directory does not expose Linux ownership metadata")
	}
	socketPath := filepath.Join(socketDir, "credential.sock")
	listener, err := ipc.ListenCredentialSocket(ipc.UnixSocketConfig{
		Path: socketPath, OwnerUID: dirStat.Uid, GroupGID: dirStat.Gid,
	})
	if err != nil {
		t.Fatalf("listen on restricted credential socket: %v", err)
	}
	defer listener.Close()

	// Capture a real kernel-authenticated connection from this test process.
	// The registration is then resolved again for the separate gRPC connection.
	probe, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		t.Fatalf("dial peer-evidence probe socket: %v", err)
	}
	accepted, err := listener.Accept()
	if err != nil {
		probe.Close()
		t.Fatalf("accept peer-evidence probe socket: %v", err)
	}
	serverProbe, ok := accepted.(*net.UnixConn)
	if !ok {
		accepted.Close()
		probe.Close()
		t.Fatal("accepted connection is not a Unix socket")
	}
	evidence, err := ipc.CaptureUnixPeer(serverProbe)
	serverProbe.Close()
	probe.Close()
	if err != nil {
		t.Fatalf("capture real Unix peer evidence: %v", err)
	}
	if evidence.CgroupPath == "/" {
		t.Skip("test process is not in a dedicated cgroup; Host workload registration correctly rejects the root cgroup")
	}

	registrationID, err := identity.NewRegistrationID()
	if err != nil {
		t.Fatal(err)
	}
	registry := identity.NewRegistry()
	registration := identity.Registration{
		ID: registrationID,
		InstallationID: "integration-installation",
		WorkloadID: "ai-module",
		PID: evidence.PID,
		UID: evidence.UID,
		GID: evidence.GID,
		BootID: evidence.BootID,
		ProcessGeneration: evidence.ProcessGeneration,
		ExecutableIdentity: evidence.ExecutableIdentity,
		ExecutableSHA256: evidence.ExecutableSHA256,
		CgroupPath: evidence.CgroupPath,
	}
	if err := registry.Register(registration); err != nil {
		t.Fatalf("register captured workload evidence: %v", err)
	}
	principal := credentialkeys.Principal{
		RegistrationID: registration.ID,
		InstallationID: registration.InstallationID,
		WorkloadID: registration.WorkloadID,
	}

	authorizer := authorization.NewAuthorizer()
	const credentialRef = "credential-integration-1"
	if err := authorizer.GrantCredentialRef(context.Background(), principal, credentialkeys.PurposeAICredentialStorage, credentialRef); err != nil {
		t.Fatalf("grant integration credential reference: %v", err)
	}
	service, err := credentialkeys.NewService(
		&integrationKeyStore{material: bytes.Repeat([]byte{0x6d}, keystore.KeySize)},
		authorizer,
	)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := credentialtransport.NewCredentialKeyServiceServer(service)
	if err != nil {
		t.Fatal(err)
	}

	grpcServer := grpc.NewServer(
		grpc.Creds(credentialtransport.NewUnixPeerCredentials()),
		grpc.UnaryInterceptor(credentialtransport.UnaryServerInterceptor(registry)),
		grpc.StreamInterceptor(credentialtransport.StreamServerInterceptor(registry)),
	)
	cryptographypb.RegisterCredentialKeyServiceServer(grpcServer, handler)
	serveErr := make(chan error, 1)
	go func() { serveErr <- grpcServer.Serve(listener) }()
	defer grpcServer.Stop()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(
		ctx,
		"passthrough:///credential-ipc",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithBlock(),
	)
	if err != nil {
		t.Fatalf("establish authenticated gRPC connection: %v", err)
	}
	defer conn.Close()
	client := cryptographypb.NewCredentialKeyServiceClient(conn)

	dek := bytes.Repeat([]byte{0x2a}, 32)
	wrapped, err := client.WrapCredentialDEK(ctx, &cryptographypb.WrapCredentialDEKRequest{
		RequestId: "integration-wrap-1",
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: credentialRef,
		EnvelopeVersion: credentialkeys.EnvelopeVersionV1,
		CipherSuite: cryptographypb.CredentialEnvelopeCipherSuite_CREDENTIAL_ENVELOPE_CIPHER_SUITE_AES_256_GCM,
		Dek: dek,
	})
	if err != nil {
		t.Fatalf("wrap DEK over authenticated Unix gRPC: %v", err)
	}
	if wrapped.GetKeyId() != "integration-kek-1" || len(wrapped.GetWrappingNonce()) != 12 || len(wrapped.GetWrappedDek()) != 48 {
		t.Fatalf("unexpected wrapped envelope: key=%q nonce=%d wrapped=%d", wrapped.GetKeyId(), len(wrapped.GetWrappingNonce()), len(wrapped.GetWrappedDek()))
	}

	unwrapped, err := client.UnwrapCredentialDEK(ctx, &cryptographypb.UnwrapCredentialDEKRequest{
		RequestId: "integration-unwrap-1",
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: credentialRef,
		EnvelopeVersion: credentialkeys.EnvelopeVersionV1,
		CipherSuite: cryptographypb.CredentialEnvelopeCipherSuite_CREDENTIAL_ENVELOPE_CIPHER_SUITE_AES_256_GCM,
		KeyId: wrapped.GetKeyId(),
		WrappingNonce: wrapped.GetWrappingNonce(),
		WrappedDek: wrapped.GetWrappedDek(),
	})
	if err != nil {
		t.Fatalf("unwrap DEK over authenticated Unix gRPC: %v", err)
	}
	if !bytes.Equal(unwrapped.GetDek(), dek) {
		t.Fatal("round-trip DEK differs from original")
	}

	// Authorization is checked independently of peer authentication.
	_, err = client.WrapCredentialDEK(ctx, &cryptographypb.WrapCredentialDEKRequest{
		RequestId: "integration-denied-1",
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: "credential-not-granted",
		EnvelopeVersion: credentialkeys.EnvelopeVersionV1,
		CipherSuite: cryptographypb.CredentialEnvelopeCipherSuite_CREDENTIAL_ENVELOPE_CIPHER_SUITE_AES_256_GCM,
		Dek: dek,
	})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied for ungranted credential ref, got %v", err)
	}

	// Revocation must be effective on an already-open gRPC connection.
	if err := registry.Revoke(registration.ID); err != nil {
		t.Fatal(err)
	}
	_, err = client.WrapCredentialDEK(ctx, &cryptographypb.WrapCredentialDEKRequest{
		RequestId: "integration-revoked-1",
		Purpose: cryptographypb.CredentialKeyPurpose_CREDENTIAL_KEY_PURPOSE_AI_CREDENTIAL_STORAGE,
		CredentialRef: credentialRef,
		EnvelopeVersion: credentialkeys.EnvelopeVersionV1,
		CipherSuite: cryptographypb.CredentialEnvelopeCipherSuite_CREDENTIAL_ENVELOPE_CIPHER_SUITE_AES_256_GCM,
		Dek: dek,
	})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated after registration revocation, got %v", err)
	}

	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, net.ErrClosed) {
			t.Fatalf("gRPC server stopped unexpectedly: %v", err)
		}
	default:
	}
}
