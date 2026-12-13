package grpc

import (
	"crypto/tls"
	"crypto/x509"
	"net/url"
	"testing"
)

func TestRequiredLifecycleSPIFFEIdentityRequiresExactAbsoluteIdentity(t *testing.T) {
	for _, value := range []string{
		"", "https://pride.test/host", "spiffe://", "spiffe://pride.test",
		"spiffe://pride.test/host?x=1", "spiffe://pride.test:8443/host",
	} {
		t.Setenv(lifecycleHostIdentityEnv, value)
		if got, err := requiredLifecycleSPIFFEIdentity(lifecycleHostIdentityEnv); err == nil {
			t.Errorf("identity %q accepted as %q", value, got)
		}
	}
	t.Setenv(lifecycleHostIdentityEnv, "spiffe://pride.test/service/host")
	got, err := requiredLifecycleSPIFFEIdentity(lifecycleHostIdentityEnv)
	if err != nil || got != "spiffe://pride.test/service/host" {
		t.Fatalf("valid Host identity = %q, %v", got, err)
	}
}

func TestVerifyLifecycleHostSPIFFEIdentityRequiresExactMatch(t *testing.T) {
	allowed, _ := url.Parse("spiffe://pride.test/service/host")
	other, _ := url.Parse("spiffe://pride.test/service/other")
	state := tls.ConnectionState{PeerCertificates: []*x509.Certificate{{URIs: []*url.URL{other, allowed}}}}
	if err := verifyLifecycleHostSPIFFEIdentity(state, allowed.String()); err != nil {
		t.Fatalf("authorized Host identity rejected: %v", err)
	}
	if err := verifyLifecycleHostSPIFFEIdentity(state, "spiffe://pride.test/service/not-host"); err == nil {
		t.Fatal("different SPIFFE identity unexpectedly accepted")
	}
	if err := verifyLifecycleHostSPIFFEIdentity(tls.ConnectionState{}, allowed.String()); err == nil {
		t.Fatal("connection without peer certificate unexpectedly accepted")
	}
}

func TestValidateLifecycleAddressRequiresLoopbackIP(t *testing.T) {
	for _, address := range []string{"127.0.0.1:50053", "[::1]:50053"} {
		if err := ValidateLifecycleAddress(address); err != nil {
			t.Errorf("ValidateLifecycleAddress(%q): %v", address, err)
		}
	}
	for _, address := range []string{":50053", "localhost:50053", "0.0.0.0:50053", "192.0.2.1:50053", "invalid"} {
		if err := ValidateLifecycleAddress(address); err == nil {
			t.Errorf("ValidateLifecycleAddress(%q) unexpectedly succeeded", address)
		}
	}
}

func TestLifecycleTransportRequiresAllMutualTLSSettings(t *testing.T) {
	for _, name := range []string{lifecycleServerCertEnv, lifecycleServerKeyEnv, lifecycleClientCAEnv, lifecycleHostIdentityEnv} {
		t.Setenv(name, "")
	}
	if credentials, err := LifecycleServerTransportCredentialsFromEnv(); err == nil || credentials != nil {
		t.Fatalf("credentials = %v, error = %v; want missing configuration error", credentials, err)
	}
}
