package grpc

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	"google.golang.org/grpc/credentials"
)

const (
	lifecycleServerCertEnv = "PRIDE_AI_LIFECYCLE_TLS_CERT_FILE"
	lifecycleServerKeyEnv  = "PRIDE_AI_LIFECYCLE_TLS_KEY_FILE"
	lifecycleClientCAEnv   = "PRIDE_AI_LIFECYCLE_TLS_CLIENT_CA_FILE"
	lifecycleHostIdentityEnv = "PRIDE_AI_LIFECYCLE_ALLOWED_HOST_SPIFFE_ID"
)

// LifecycleTransportCredentials is an opaque marker for credentials created
// by the exact-identity Host lifecycle TLS policy. Its inner credentials cannot
// be supplied or replaced by callers outside this package.
type LifecycleTransportCredentials struct {
	inner credentials.TransportCredentials
}

func (c *LifecycleTransportCredentials) GRPCCredentials() credentials.TransportCredentials {
	if c == nil { return nil }
	return c.inner
}

// LifecycleServerTransportCredentialsFromEnv creates credentials exclusively
// for the private Host control-plane listener. Unlike the SDK listener, this
// endpoint has no insecure-local mode and accepts exactly one Host SPIFFE ID.
func LifecycleServerTransportCredentialsFromEnv() (*LifecycleTransportCredentials, error) {
	certFile, err := requiredLifecycleValue(lifecycleServerCertEnv)
	if err != nil { return nil, err }
	keyFile, err := requiredLifecycleValue(lifecycleServerKeyEnv)
	if err != nil { return nil, err }
	caFile, err := requiredLifecycleValue(lifecycleClientCAEnv)
	if err != nil { return nil, err }
	expectedIdentity, err := requiredLifecycleSPIFFEIdentity(lifecycleHostIdentityEnv)
	if err != nil { return nil, err }

	certificate, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil { return nil, fmt.Errorf("load AI Module lifecycle TLS certificate: %w", err) }
	caPEM, err := os.ReadFile(caFile)
	if err != nil { return nil, fmt.Errorf("read AI Module lifecycle client CA bundle: %w", err) }
	clientCAs := x509.NewCertPool()
	if !clientCAs.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("AI Module lifecycle client CA bundle contains no valid certificates")
	}
	return &LifecycleTransportCredentials{inner: credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS13,
		Certificates: []tls.Certificate{certificate},
		ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs: clientCAs,
		VerifyConnection: func(state tls.ConnectionState) error {
			return verifyLifecycleHostSPIFFEIdentity(state, expectedIdentity)
		},
	})}, nil
}

func requiredLifecycleValue(name string) (string, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" { return "", fmt.Errorf("%s is required for the Host credential lifecycle listener", name) }
	return value, nil
}

func requiredLifecycleSPIFFEIdentity(name string) (string, error) {
	value, err := requiredLifecycleValue(name)
	if err != nil { return "", err }
	identity, err := url.Parse(value)
	if err != nil || identity.Scheme != "spiffe" || identity.Host == "" || identity.Path == "" ||
		identity.RawQuery != "" || identity.Fragment != "" || identity.User != nil || identity.Port() != "" {
		return "", fmt.Errorf("%s must be an absolute SPIFFE ID (spiffe://trust-domain/path)", name)
	}
	return identity.String(), nil
}

func verifyLifecycleHostSPIFFEIdentity(state tls.ConnectionState, expected string) error {
	if len(state.PeerCertificates) == 0 {
		return fmt.Errorf("AI Module lifecycle client certificate is missing")
	}
	for _, uri := range state.PeerCertificates[0].URIs {
		if uri.String() == expected {
			return nil
		}
	}
	return fmt.Errorf("AI Module lifecycle client certificate does not contain the authorized Host SPIFFE identity")
}

// ValidateLifecycleAddress restricts the private control-plane listener to a
// loopback IP. The Host and AI Module are local peers; TLS is still mandatory.
func ValidateLifecycleAddress(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return fmt.Errorf("Host credential lifecycle listener requires an explicit loopback IP, got %q", address)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("Host credential lifecycle listener must bind to loopback, got %q", address)
	}
	return nil
}
