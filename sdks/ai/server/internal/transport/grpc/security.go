package grpc

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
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

func ValidateLoopbackListenAddress(address string) error {
	if !isLoopbackAddress(address) {
		return fmt.Errorf("AI SDK listener must use a loopback address until inbound client authentication is implemented; got %q", address)
	}
	return nil
}

func isLoopbackAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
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
