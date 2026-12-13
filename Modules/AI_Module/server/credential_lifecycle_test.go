package server

import (
	"crypto/tls"
	"testing"

	"pride-ai-module/credential"
	credentiallifecycle "pride-ai-module/credentiallifecycle"

	"google.golang.org/grpc/credentials"
)

func TestCredentialLifecycleGRPCServerRequiresMTLSCredentials(t *testing.T) {
	service, err := credentiallifecycle.NewPayloadService(credential.NewService(credential.NewMemoryStore()))
	if err != nil { t.Fatal(err) }
	if _, err := NewCredentialLifecycleGRPCServer(service, "127.0.0.1:0", nil); err == nil {
		t.Fatal("server unexpectedly accepted nil transport credentials")
	}
	tlsCredentials := credentials.NewTLS(&tls.Config{MinVersion:tls.VersionTLS13})
	if _, err := NewCredentialLifecycleGRPCServer(service, "", tlsCredentials); err == nil {
		t.Fatal("server unexpectedly accepted empty address")
	}
	if _, err := NewCredentialLifecycleGRPCServer(service, "0.0.0.0:50053", tlsCredentials); err == nil {
		t.Fatal("server unexpectedly accepted a non-loopback address")
	}
}
