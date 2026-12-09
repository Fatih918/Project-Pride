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
	"google.golang.org/grpc/credentials/insecure"
)

// ModuleTransportCredentialsFromEnv creates the downstream SDK → AI Module
// transport credentials. Production mode uses mutual TLS; plaintext is
// available only when explicitly selected for a loopback-only development run.
func ModuleTransportCredentialsFromEnv(moduleAddress string) (credentials.TransportCredentials, error) {
	mode := strings.TrimSpace(os.Getenv("PRIDE_AI_TRANSPORT_MODE"))
	switch mode {
	case "insecure-local":
		if !isLoopbackAddress(moduleAddress) {
			return nil, fmt.Errorf("insecure-local AI Module transport requires a loopback address, got %q", moduleAddress)
		}
		return insecure.NewCredentials(), nil
	case "mtls":
		caFile, err := requiredFile("PRIDE_AI_MODULE_TLS_CA_FILE")
		if err != nil {
			return nil, err
		}
		certFile, err := requiredFile("PRIDE_AI_MODULE_TLS_CLIENT_CERT_FILE")
		if err != nil {
			return nil, err
		}
		keyFile, err := requiredFile("PRIDE_AI_MODULE_TLS_CLIENT_KEY_FILE")
		if err != nil {
			return nil, err
		}

		caPEM, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read AI Module server CA bundle: %w", err)
		}
		roots := x509.NewCertPool()
		if ok := roots.AppendCertsFromPEM(caPEM); !ok {
			return nil, fmt.Errorf("AI Module server CA bundle contains no valid certificates")
		}
		certificate, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, fmt.Errorf("load AI SDK client TLS certificate: %w", err)
		}

		return credentials.NewTLS(&tls.Config{
			MinVersion:   tls.VersionTLS13,
			RootCAs:      roots,
			Certificates: []tls.Certificate{certificate},
		}), nil
	default:
		return nil, fmt.Errorf("PRIDE_AI_TRANSPORT_MODE must be %q or %q", "mtls", "insecure-local")
	}
}

// SDKServerTransportCredentialsFromEnv secures the SDK Server ingress.
// Production mTLS requires a trusted client CA and an exact caller SPIFFE URI.
// Explicit insecure-local mode is permitted only on a loopback listener.
func SDKServerTransportCredentialsFromEnv(sdkAddress string) (credentials.TransportCredentials, error) {
	mode := strings.TrimSpace(os.Getenv("PRIDE_AI_TRANSPORT_MODE"))
	switch mode {
	case "insecure-local":
		if err := ValidateLoopbackListenAddress(sdkAddress); err != nil {
			return nil, err
		}
		return nil, nil
	case "mtls":
		certFile, err := requiredFile("PRIDE_AI_SDK_TLS_CERT_FILE")
		if err != nil {
			return nil, err
		}
		keyFile, err := requiredFile("PRIDE_AI_SDK_TLS_KEY_FILE")
		if err != nil {
			return nil, err
		}
		clientCAFile, err := requiredFile("PRIDE_AI_SDK_TLS_CLIENT_CA_FILE")
		if err != nil {
			return nil, err
		}
		expectedIdentity, err := requiredSPIFFEIdentity("PRIDE_AI_SDK_ALLOWED_CLIENT_SPIFFE_ID")
		if err != nil {
			return nil, err
		}

		certificate, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, fmt.Errorf("load AI SDK Server TLS certificate: %w", err)
		}
		caPEM, err := os.ReadFile(clientCAFile)
		if err != nil {
			return nil, fmt.Errorf("read AI SDK client CA bundle: %w", err)
		}
		clientCAs := x509.NewCertPool()
		if !clientCAs.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("AI SDK client CA bundle contains no valid certificates")
		}

		return credentials.NewTLS(&tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{certificate},
			ClientAuth:   tls.RequireAndVerifyClientCert,
			ClientCAs:    clientCAs,
			VerifyConnection: func(state tls.ConnectionState) error {
				return verifyClientSPIFFEIdentity(state, expectedIdentity)
			},
		}), nil
	default:
		return nil, fmt.Errorf("PRIDE_AI_TRANSPORT_MODE must be %q or %q", "mtls", "insecure-local")
	}
}

func ValidateLoopbackListenAddress(address string) error {
	if !isLoopbackAddress(address) {
		return fmt.Errorf("insecure-local AI SDK listener must use a loopback address; got %q", address)
	}
	return nil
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
		return fmt.Errorf("AI SDK client certificate is missing")
	}
	for _, identity := range state.PeerCertificates[0].URIs {
		if identity.String() == expected { return nil }
	}
	return fmt.Errorf("AI SDK client certificate does not contain the authorized SPIFFE identity %q", expected)
}

func isLoopbackAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func requiredFile(name string) (string, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return "", fmt.Errorf("%s is required when PRIDE_AI_TRANSPORT_MODE=%q", name, "mtls")
	}
	return value, nil
}
