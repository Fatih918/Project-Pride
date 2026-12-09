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
	TransportModeMTLS          = "mtls"
	TransportModeInsecureLocal = "insecure-local"
)

const (
	moduleServerCertEnv             = "PRIDE_AI_MODULE_TLS_CERT_FILE"
	moduleServerKeyEnv              = "PRIDE_AI_MODULE_TLS_KEY_FILE"
	moduleClientCAEnv               = "PRIDE_AI_MODULE_TLS_CLIENT_CA_FILE"
	moduleAllowedClientIdentityEnv  = "PRIDE_AI_MODULE_ALLOWED_CLIENT_SPIFFE_ID"
)

// ServerTransportCredentialsFromEnv loads the AI Module's inbound transport
// credentials. Production mode requires mutual TLS; plaintext is available
// only through the explicit insecure-local development mode.
func ServerTransportCredentialsFromEnv() (credentials.TransportCredentials, error) {
	mode := strings.TrimSpace(os.Getenv("PRIDE_AI_TRANSPORT_MODE"))
	switch mode {
	case TransportModeInsecureLocal:
		return nil, nil
	case TransportModeMTLS:
		certFile, err := requiredFile(moduleServerCertEnv)
		if err != nil {
			return nil, err
		}
		keyFile, err := requiredFile(moduleServerKeyEnv)
		if err != nil {
			return nil, err
		}
		clientCAFile, err := requiredFile(moduleClientCAEnv)
		if err != nil {
			return nil, err
		}
		expectedClientIdentity, err := requiredSPIFFEIdentity(moduleAllowedClientIdentityEnv)
		if err != nil {
			return nil, err
		}

		certificate, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, fmt.Errorf("load AI Module TLS certificate: %w", err)
		}
		clientCAPEM, err := os.ReadFile(clientCAFile)
		if err != nil {
			return nil, fmt.Errorf("read AI Module client CA bundle: %w", err)
		}
		clientCAs := x509.NewCertPool()
		if ok := clientCAs.AppendCertsFromPEM(clientCAPEM); !ok {
			return nil, fmt.Errorf("AI Module client CA bundle contains no valid certificates")
		}

		return credentials.NewTLS(&tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{certificate},
			ClientAuth:   tls.RequireAndVerifyClientCert,
			ClientCAs:    clientCAs,
			VerifyConnection: func(state tls.ConnectionState) error {
				return verifyClientSPIFFEIdentity(state, expectedClientIdentity)
			},
		}), nil
	default:
		return nil, fmt.Errorf(
			"PRIDE_AI_TRANSPORT_MODE must be %q or %q",
			TransportModeMTLS,
			TransportModeInsecureLocal,
		)
	}
}

func requiredSPIFFEIdentity(name string) (string, error) {
	value, err := requiredFile(name)
	if err != nil {
		return "", err
	}
	identity, err := url.Parse(value)
	if err != nil || identity.Scheme != "spiffe" || identity.Host == "" ||
		identity.Path == "" || identity.RawQuery != "" || identity.Fragment != "" ||
		identity.User != nil || identity.Port() != "" {
		return "", fmt.Errorf("%s must be an absolute SPIFFE ID (spiffe://trust-domain/path)", name)
	}
	return identity.String(), nil
}

func verifyClientSPIFFEIdentity(state tls.ConnectionState, expected string) error {
	if len(state.PeerCertificates) == 0 {
		return fmt.Errorf("AI Module client certificate is missing")
	}
	leaf := state.PeerCertificates[0]
	for _, identity := range leaf.URIs {
		if identity.String() == expected {
			return nil
		}
	}
	return fmt.Errorf("AI Module client certificate does not contain the authorized SPIFFE identity %q", expected)
}

func requiredFile(name string) (string, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return "", fmt.Errorf("%s is required when PRIDE_AI_TRANSPORT_MODE=%q", name, TransportModeMTLS)
	}
	return value, nil
}

// ValidateInsecureLocalAddress prevents the plaintext development profile
// from binding the AI Module to a non-loopback interface.
func ValidateInsecureLocalAddress(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return fmt.Errorf("insecure-local AI Module transport requires an explicit loopback host, got %q", address)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("insecure-local AI Module transport requires a loopback address, got %q", address)
	}
	return nil
}
