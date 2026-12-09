package grpc

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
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

func TestModuleTransportCredentialsRequireExplicitMode(t *testing.T) {
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", "")
	if credentials, err := ModuleTransportCredentialsFromEnv("127.0.0.1:50052"); err == nil || credentials != nil {
		t.Fatalf("credentials = %v, error = %v; want explicit-mode error", credentials, err)
	}
}

func TestModuleTransportCredentialsInsecureLocalRequiresLoopback(t *testing.T) {
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", "insecure-local")
	credentials, err := ModuleTransportCredentialsFromEnv("127.0.0.1:50052")
	if err != nil {
		t.Fatalf("load loopback insecure credentials: %v", err)
	}
	if credentials == nil {
		t.Fatal("insecure-local transport credentials are nil")
	}
	if credentials, err := ModuleTransportCredentialsFromEnv("0.0.0.0:50052"); err == nil || credentials != nil {
		t.Fatalf("credentials = %v, error = %v; want non-loopback rejection", credentials, err)
	}
}

func TestModuleTransportCredentialsLoadMutualTLS(t *testing.T) {
	caFile, certFile, keyFile := writeSDKTransportTestCertificate(t)
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", "mtls")
	t.Setenv("PRIDE_AI_MODULE_TLS_CA_FILE", caFile)
	t.Setenv("PRIDE_AI_MODULE_TLS_CLIENT_CERT_FILE", certFile)
	t.Setenv("PRIDE_AI_MODULE_TLS_CLIENT_KEY_FILE", keyFile)

	credentials, err := ModuleTransportCredentialsFromEnv("127.0.0.1:50052")
	if err != nil {
		t.Fatalf("load mTLS client credentials: %v", err)
	}
	if credentials == nil {
		t.Fatal("mTLS client credentials are nil")
	}
}

func TestModuleTransportCredentialsRejectInvalidCA(t *testing.T) {
	_, certFile, keyFile := writeSDKTransportTestCertificate(t)
	invalidCA := filepath.Join(t.TempDir(), "invalid-ca.pem")
	if err := os.WriteFile(invalidCA, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("write invalid CA: %v", err)
	}
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", "mtls")
	t.Setenv("PRIDE_AI_MODULE_TLS_CA_FILE", invalidCA)
	t.Setenv("PRIDE_AI_MODULE_TLS_CLIENT_CERT_FILE", certFile)
	t.Setenv("PRIDE_AI_MODULE_TLS_CLIENT_KEY_FILE", keyFile)

	if credentials, err := ModuleTransportCredentialsFromEnv("127.0.0.1:50052"); err == nil || credentials != nil {
		t.Fatalf("credentials = %v, error = %v; want invalid CA error", credentials, err)
	}
}

func TestSDKServerTransportCredentialsRequireExplicitMode(t *testing.T) {
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", "")
	if credentials, err := SDKServerTransportCredentialsFromEnv("127.0.0.1:50051"); err == nil || credentials != nil {
		t.Fatalf("credentials = %v, error = %v; want explicit-mode error", credentials, err)
	}
}

func TestSDKServerTransportCredentialsInsecureLocalRequiresLoopback(t *testing.T) {
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", "insecure-local")
	credentials, err := SDKServerTransportCredentialsFromEnv("127.0.0.1:50051")
	if err != nil || credentials != nil {
		t.Fatalf("credentials = %v, error = %v; want nil credentials for loopback plaintext", credentials, err)
	}
	if credentials, err := SDKServerTransportCredentialsFromEnv("0.0.0.0:50051"); err == nil || credentials != nil {
		t.Fatalf("credentials = %v, error = %v; want non-loopback rejection", credentials, err)
	}
}

func TestSDKServerTransportCredentialsLoadMutualTLS(t *testing.T) {
	caFile, certFile, keyFile := writeSDKTransportTestCertificate(t)
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", "mtls")
	t.Setenv("PRIDE_AI_SDK_TLS_CERT_FILE", certFile)
	t.Setenv("PRIDE_AI_SDK_TLS_KEY_FILE", keyFile)
	t.Setenv("PRIDE_AI_SDK_TLS_CLIENT_CA_FILE", caFile)
	t.Setenv("PRIDE_AI_SDK_ALLOWED_CLIENT_SPIFFE_ID", "spiffe://pride.local/service/pride-host")

	credentials, err := SDKServerTransportCredentialsFromEnv("0.0.0.0:50051")
	if err != nil {
		t.Fatalf("load SDK ingress mTLS credentials: %v", err)
	}
	if credentials == nil {
		t.Fatal("SDK ingress mTLS credentials are nil")
	}
}

func TestSDKServerTransportCredentialsRequireClientIdentity(t *testing.T) {
	caFile, certFile, keyFile := writeSDKTransportTestCertificate(t)
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", "mtls")
	t.Setenv("PRIDE_AI_SDK_TLS_CERT_FILE", certFile)
	t.Setenv("PRIDE_AI_SDK_TLS_KEY_FILE", keyFile)
	t.Setenv("PRIDE_AI_SDK_TLS_CLIENT_CA_FILE", caFile)
	t.Setenv("PRIDE_AI_SDK_ALLOWED_CLIENT_SPIFFE_ID", "")
	if credentials, err := SDKServerTransportCredentialsFromEnv("127.0.0.1:50051"); err == nil || credentials != nil {
		t.Fatalf("credentials = %v, error = %v; want required identity error", credentials, err)
	}
}

func TestSDKServerTransportCredentialsRejectInvalidClientCA(t *testing.T) {
	_, certFile, keyFile := writeSDKTransportTestCertificate(t)
	invalidCA := filepath.Join(t.TempDir(), "invalid-client-ca.pem")
	if err := os.WriteFile(invalidCA, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("write invalid CA: %v", err)
	}
	t.Setenv("PRIDE_AI_TRANSPORT_MODE", "mtls")
	t.Setenv("PRIDE_AI_SDK_TLS_CERT_FILE", certFile)
	t.Setenv("PRIDE_AI_SDK_TLS_KEY_FILE", keyFile)
	t.Setenv("PRIDE_AI_SDK_TLS_CLIENT_CA_FILE", invalidCA)
	t.Setenv("PRIDE_AI_SDK_ALLOWED_CLIENT_SPIFFE_ID", "spiffe://pride.local/service/pride-host")
	if credentials, err := SDKServerTransportCredentialsFromEnv("127.0.0.1:50051"); err == nil || credentials != nil {
		t.Fatalf("credentials = %v, error = %v; want invalid CA error", credentials, err)
	}
}

func TestVerifySDKCallerSPIFFEIdentityRequiresExactMatch(t *testing.T) {
	authorized, _ := url.Parse("spiffe://pride.local/service/pride-host")
	other, _ := url.Parse("spiffe://pride.local/service/other")
	state := tls.ConnectionState{PeerCertificates: []*x509.Certificate{{URIs: []*url.URL{other, authorized}}}}
	if err := verifyClientSPIFFEIdentity(state, authorized.String()); err != nil {
		t.Fatalf("authorized caller rejected: %v", err)
	}
	if err := verifyClientSPIFFEIdentity(state, "spiffe://pride.local/service/not-host"); err == nil {
		t.Fatal("unexpectedly accepted a different caller identity")
	}
	if err := verifyClientSPIFFEIdentity(tls.ConnectionState{}, authorized.String()); err == nil {
		t.Fatal("unexpectedly accepted a missing peer certificate")
	}
}


func TestRequiredSPIFFEIdentityRejectsMalformedValues(t *testing.T) {
	for _, value := range []string{
		"https://pride.local/service/host",
		"spiffe://",
		"spiffe://pride.local",
		"spiffe://pride.local/service?query=1",
		"spiffe://pride.local:8443/service/host",
	} {
		t.Setenv("PRIDE_AI_SDK_ALLOWED_CLIENT_SPIFFE_ID", value)
		if identity, err := requiredSPIFFEIdentity("PRIDE_AI_SDK_ALLOWED_CLIENT_SPIFFE_ID"); err == nil {
			t.Errorf("requiredSPIFFEIdentity(%q) = %q; want validation error", value, identity)
		}
	}
}

func TestValidateLoopbackListenAddress(t *testing.T) {
	for _, address := range []string{"127.0.0.1:50051", "[::1]:50051"} {
		if err := ValidateLoopbackListenAddress(address); err != nil {
			t.Errorf("ValidateLoopbackListenAddress(%q): %v", address, err)
		}
	}
	for _, address := range []string{":50051", "0.0.0.0:50051", "192.0.2.1:50051", "invalid"} {
		if err := ValidateLoopbackListenAddress(address); err == nil {
			t.Errorf("ValidateLoopbackListenAddress(%q) unexpectedly succeeded", address)
		}
	}
}

func writeSDKTransportTestCertificate(t *testing.T) (string, string, string) {
	t.Helper()
	directory := t.TempDir()

	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "PRIDE AI SDK test CA"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:            []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		URIs:                  []*url.URL{mustSDKTestSPIFFEURL(t, "spiffe://pride.local/service/pride-host")},
	}
	certificateDER, err := x509.CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		t.Fatalf("create test certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(privateKey)
	if err != nil {
		t.Fatalf("marshal test key: %v", err)
	}

	caFile := filepath.Join(directory, "ca.pem")
	certificateFile := filepath.Join(directory, "client.pem")
	keyFile := filepath.Join(directory, "client-key.pem")
	certificatePEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificateDER})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(caFile, certificatePEM, 0o600); err != nil {
		t.Fatalf("write test CA: %v", err)
	}
	if err := os.WriteFile(certificateFile, certificatePEM, 0o600); err != nil {
		t.Fatalf("write test client certificate: %v", err)
	}
	if err := os.WriteFile(keyFile, keyPEM, 0o600); err != nil {
		t.Fatalf("write test client key: %v", err)
	}
	return caFile, certificateFile, keyFile
}

func mustSDKTestSPIFFEURL(t *testing.T, value string) *url.URL {
	t.Helper()
	identity, err := url.Parse(value)
	if err != nil {
		t.Fatalf("parse test SPIFFE identity: %v", err)
	}
	return identity
}
