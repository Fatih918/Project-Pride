package grpc

import (
	"crypto/ecdsa"
	"crypto/tls"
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
)

func TestServerTransportCredentialsRequireExplicitMode(t *testing.T) {
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", "")
	if credentials, err := ServerTransportCredentialsFromEnv(); err == nil || credentials != nil {
		t.Fatalf("credentials = %v, error = %v; want explicit-mode error", credentials, err)
	}
}

func TestServerTransportCredentialsAllowExplicitInsecureLocal(t *testing.T) {
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", TransportModeInsecureLocal)
	credentials, err := ServerTransportCredentialsFromEnv()
	if err != nil {
		t.Fatalf("load insecure-local credentials: %v", err)
	}
	if credentials != nil {
		t.Fatal("insecure-local mode must not create TLS credentials")
	}
}

func TestServerTransportCredentialsLoadMutualTLS(t *testing.T) {
	certFile, keyFile, caFile := writeTransportTestCertificate(t)
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", TransportModeMTLS)
	t.Setenv(moduleServerCertEnv, certFile)
	t.Setenv(moduleServerKeyEnv, keyFile)
	t.Setenv(moduleClientCAEnv, caFile)
	t.Setenv(moduleAllowedClientIdentityEnv, "spiffe://pride.test/service/ai-sdk-server")

	credentials, err := ServerTransportCredentialsFromEnv()
	if err != nil {
		t.Fatalf("load mTLS credentials: %v", err)
	}
	if credentials == nil {
		t.Fatal("mTLS credentials are nil")
	}
}

func TestServerTransportCredentialsRejectInvalidCA(t *testing.T) {
	certFile, keyFile, _ := writeTransportTestCertificate(t)
	invalidCA := filepath.Join(t.TempDir(), "invalid-ca.pem")
	if err := os.WriteFile(invalidCA, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("write invalid CA: %v", err)
	}
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", TransportModeMTLS)
	t.Setenv(moduleServerCertEnv, certFile)
	t.Setenv(moduleServerKeyEnv, keyFile)
	t.Setenv(moduleClientCAEnv, invalidCA)
	t.Setenv(moduleAllowedClientIdentityEnv, "spiffe://pride.test/service/ai-sdk-server")

	if credentials, err := ServerTransportCredentialsFromEnv(); err == nil || credentials != nil {
		t.Fatalf("credentials = %v, error = %v; want invalid CA error", credentials, err)
	}
}


func TestServerTransportCredentialsRequireAllowedClientIdentity(t *testing.T) {
	certFile, keyFile, caFile := writeTransportTestCertificate(t)
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", TransportModeMTLS)
	t.Setenv(moduleServerCertEnv, certFile)
	t.Setenv(moduleServerKeyEnv, keyFile)
	t.Setenv(moduleClientCAEnv, caFile)
	t.Setenv(moduleAllowedClientIdentityEnv, "")

	if credentials, err := ServerTransportCredentialsFromEnv(); err == nil || credentials != nil {
		t.Fatalf("credentials = %v, error = %v; want missing identity error", credentials, err)
	}
}

func TestRequiredSPIFFEIdentityRejectsMalformedValues(t *testing.T) {
	for _, value := range []string{
		"https://pride.test/service/ai-sdk-server",
		"spiffe://",
		"spiffe://pride.test",
		"spiffe://pride.test/service?query=1",
		"spiffe://pride.test:8443/service",
	} {
		t.Setenv(moduleAllowedClientIdentityEnv, value)
		if identity, err := requiredSPIFFEIdentity(moduleAllowedClientIdentityEnv); err == nil {
			t.Errorf("requiredSPIFFEIdentity(%q) = %q; want validation error", value, identity)
		}
	}
}

func TestVerifyClientSPIFFEIdentityRequiresExactMatch(t *testing.T) {
	authorized, _ := url.Parse("spiffe://pride.test/service/ai-sdk-server")
	other, _ := url.Parse("spiffe://pride.test/service/other")
	state := tls.ConnectionState{
		PeerCertificates: []*x509.Certificate{{URIs: []*url.URL{other, authorized}}},
	}
	if err := verifyClientSPIFFEIdentity(state, authorized.String()); err != nil {
		t.Fatalf("authorized identity rejected: %v", err)
	}
	if err := verifyClientSPIFFEIdentity(state, "spiffe://pride.test/service/not-ai-sdk"); err == nil {
		t.Fatal("unexpectedly accepted a different SPIFFE identity")
	}
	if err := verifyClientSPIFFEIdentity(tls.ConnectionState{}, authorized.String()); err == nil {
		t.Fatal("unexpectedly accepted a connection without a peer certificate")
	}
}

func TestValidateInsecureLocalAddress(t *testing.T) {
	for _, address := range []string{"127.0.0.1:50052", "[::1]:50052"} {
		if err := ValidateInsecureLocalAddress(address); err != nil {
			t.Errorf("ValidateInsecureLocalAddress(%q): %v", address, err)
		}
	}
	for _, address := range []string{":50052", "0.0.0.0:50052", "192.0.2.1:50052", "invalid"} {
		if err := ValidateInsecureLocalAddress(address); err == nil {
			t.Errorf("ValidateInsecureLocalAddress(%q) unexpectedly succeeded", address)
		}
	}
}

func writeTransportTestCertificate(t *testing.T) (string, string, string) {
	t.Helper()
	directory := t.TempDir()

	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "PRIDE AI Module test CA"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:            []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		URIs:                  []*url.URL{mustTestSPIFFEURL(t, "spiffe://pride.test/service/ai-sdk-server")},
	}
	certificateDER, err := x509.CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		t.Fatalf("create test certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(privateKey)
	if err != nil {
		t.Fatalf("marshal test key: %v", err)
	}

	certificateFile := filepath.Join(directory, "certificate.pem")
	keyFile := filepath.Join(directory, "key.pem")
	caFile := filepath.Join(directory, "ca.pem")
	if err := os.WriteFile(certificateFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificateDER}), 0o600); err != nil {
		t.Fatalf("write test certificate: %v", err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatalf("write test key: %v", err)
	}
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificateDER}), 0o600); err != nil {
		t.Fatalf("write test CA: %v", err)
	}
	return certificateFile, keyFile, caFile
}

func mustTestSPIFFEURL(t *testing.T, value string) *url.URL {
	t.Helper()
	identity, err := url.Parse(value)
	if err != nil {
		t.Fatalf("parse test SPIFFE identity: %v", err)
	}
	return identity
}
