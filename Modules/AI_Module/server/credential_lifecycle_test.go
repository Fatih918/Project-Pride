package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pride-ai-module/configuration"
	"pride-ai-module/credential"
	credentiallifecycle "pride-ai-module/credentiallifecycle"
	grpcsecurity "pride-ai-module/transport/grpc"
)

func TestCredentialLifecycleGRPCServerRequiresPolicyIssuedMTLSCredentials(t *testing.T) {
	service, err := credentiallifecycle.NewPayloadService(credential.NewService(credential.NewMemoryStore()))
	if err != nil {
		t.Fatal(err)
	}
	configurations := configuration.NewMemoryStore()
	manager := configuration.NewConfigurationService(configurations, nil)
	if _, err := NewCredentialLifecycleGRPCServer(service, configurations, manager, "127.0.0.1:0", nil); err == nil {
		t.Fatal("server unexpectedly accepted missing mTLS credentials")
	}
	if _, err := NewCredentialLifecycleGRPCServer(service, configurations, manager, "", nil); err == nil {
		t.Fatal("server unexpectedly accepted empty address")
	}
	if _, err := NewCredentialLifecycleGRPCServer(service, configurations, manager, "0.0.0.0:50053", nil); err == nil {
		t.Fatal("server unexpectedly accepted a non-loopback address")
	}
	if _, err := NewCredentialLifecycleGRPCServer(service, nil, manager, "127.0.0.1:0", nil); err == nil {
		t.Fatal("server unexpectedly accepted missing configuration reader")
	}
	if _, err := NewCredentialLifecycleGRPCServer(service, configurations, nil, "127.0.0.1:0", &grpcsecurity.LifecycleTransportCredentials{}); err == nil {
		t.Fatal("server unexpectedly accepted missing configuration manager")
	}
	if _, err := NewCredentialLifecycleGRPCServer(service, configurations, manager, "127.0.0.1:0", &grpcsecurity.LifecycleTransportCredentials{}); err == nil {
		t.Fatal("server unexpectedly accepted a zero-value transport policy")
	}
}

func TestCredentialLifecycleListenerRegistersManagementOnlyOnPrivateMTLSServer(t *testing.T) {
	certFile, keyFile, caFile := writeLifecycleServerTestCertificate(t)
	t.Setenv("PRIDE_AI_LIFECYCLE_TLS_CERT_FILE", certFile)
	t.Setenv("PRIDE_AI_LIFECYCLE_TLS_KEY_FILE", keyFile)
	t.Setenv("PRIDE_AI_LIFECYCLE_TLS_CLIENT_CA_FILE", caFile)
	t.Setenv("PRIDE_AI_LIFECYCLE_ALLOWED_HOST_SPIFFE_ID", "spiffe://pride.test/service/host")

	transportCredentials, err := grpcsecurity.LifecycleServerTransportCredentialsFromEnv()
	if err != nil {
		t.Fatalf("create exact-identity mTLS policy: %v", err)
	}
	payloadService, err := credentiallifecycle.NewPayloadService(credential.NewService(credential.NewMemoryStore()))
	if err != nil {
		t.Fatal(err)
	}
	configurations := configuration.NewMemoryStore()
	manager := configuration.NewConfigurationService(configurations, nil)
	server, err := NewCredentialLifecycleGRPCServer(payloadService, configurations, manager, "127.0.0.1:0", transportCredentials)
	if err != nil {
		t.Fatalf("create private control-plane server: %v", err)
	}
	defer server.Stop()

	services := server.server.GetServiceInfo()
	for _, name := range []string{
		"pride.credentials.v1.CredentialLifecycleService",
		"pride.ai.management.v1.ManagementControlPlaneService",
	} {
		if _, ok := services[name]; !ok {
			t.Errorf("private listener did not register %q", name)
		}
	}
	if server.Address() == "" {
		t.Fatal("private listener has no bound address")
	}
}

func writeLifecycleServerTestCertificate(t *testing.T) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	identity, err := url.Parse("spiffe://pride.test/service/host")
	if err != nil {
		t.Fatalf("parse SPIFFE identity: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{CommonName: "PRIDE test Host"},
		NotBefore: time.Now().Add(-time.Minute),
		NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA: true,
		DNSNames: []string{"ai-module.test"},
		URIs: []*url.URL{identity},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	certFile := filepath.Join(dir, "certificate.pem")
	keyFile := filepath.Join(dir, "key.pem")
	caFile := filepath.Join(dir, "ca.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	for path, data := range map[string][]byte{certFile: certPEM, keyFile: keyPEM, caFile: certPEM} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	return certFile, keyFile, caFile
}
