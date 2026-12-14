package credentialtransport

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"testing"
	"encoding/pem"
	"time"

	"pride-host/credentialkeys"
	"pride-host/credentialledger"
	credentiallifecyclepb "pride-host/credentialtransport/gen/pride/credentials/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

type payloadVerifierMTLSServer struct {
	credentiallifecyclepb.UnimplementedCredentialLifecycleServiceServer
	calls int
	ref string
}

func (s *payloadVerifierMTLSServer) VerifyCredentialPayload(_ context.Context, req *credentiallifecyclepb.VerifyCredentialPayloadRequest) (*credentiallifecyclepb.VerifyCredentialPayloadResponse, error) {
	s.calls++
	s.ref = req.GetCredentialRef()
	return &credentiallifecyclepb.VerifyCredentialPayloadResponse{}, nil
}

func TestLifecyclePayloadVerifierUsesPinnedMutualTLSConnection(t *testing.T) {
	caCert, caKey, caPEM := makeTestCA(t)
	serverCert, serverKey := issueTestCertificate(t, caCert, caKey, testModuleSPIFFE, []string{"localhost"}, x509.ExtKeyUsageServerAuth)
	hostCert, hostKey := issueTestCertificate(t, caCert, caKey, testHostSPIFFE, nil, x509.ExtKeyUsageClientAuth)

	dir := t.TempDir()
	serverCertFile := writeTestFile(t, dir, "module.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverCert}))
	serverKeyFile := writeTestFile(t, dir, "module.key", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: mustMarshalECKey(t, serverKey)}))
	hostCertFile := writeTestFile(t, dir, "host.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: hostCert}))
	hostKeyFile := writeTestFile(t, dir, "host.key", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: mustMarshalECKey(t, hostKey)}))
	caFile := writeTestFile(t, dir, "ca.pem", caPEM)

	clientCAPool := x509.NewCertPool()
	clientCAPool.AddCert(caCert)
	serverTLS := &tls.Config{
		MinVersion: tls.VersionTLS13,
		Certificates: []tls.Certificate{mustLoadPair(t, serverCertFile, serverKeyFile)},
		ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs: clientCAPool,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 {
				return errors.New("Host client certificate missing")
			}
			for _, uri := range state.PeerCertificates[0].URIs {
				if uri.String() == testHostSPIFFE {
					return nil
				}
			}
			return errors.New("wrong Host SPIFFE identity")
		},
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	rpcServer := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)))
	handler := &payloadVerifierMTLSServer{}
	credentiallifecyclepb.RegisterCredentialLifecycleServiceServer(rpcServer, handler)
	go func() { _ = rpcServer.Serve(listener) }()
	defer rpcServer.Stop()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := NewLifecycleClient(ctx, LifecycleClientConfig{
		Address: listener.Addr().String(),
		ServerName: "localhost",
		ServerSPIFFEID: testModuleSPIFFE,
		HostSPIFFEID: testHostSPIFFE,
		ClientCertFile: hostCertFile,
		ClientKeyFile: hostKeyFile,
		ServerCAFile: caFile,
	})
	if err != nil {
		t.Fatalf("establish mTLS lifecycle client: %v", err)
	}
	defer client.Close()

	verifier, err := NewLifecyclePayloadVerifier(client)
	if err != nil {
		t.Fatal(err)
	}
	key := credentialledger.Key{
		InstallationID: "installation-1",
		WorkloadID: "ai-module",
		Purpose: credentialkeys.PurposeAICredentialStorage,
		CredentialRef: "cred_mtls_verify",
	}
	if err := verifier.VerifyCredential(ctx, key); err != nil {
		t.Fatalf("verify payload over mTLS: %v", err)
	}
	if handler.calls != 1 || handler.ref != key.CredentialRef {
		t.Fatalf("Module RPC calls/ref = %d/%q", handler.calls, handler.ref)
	}
}
