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
	if _, err := NewCredentialLifecycleGRPCServer(service, "", credentials.NewTLS(&tls.Config{MinVersion:tls.VersionTLS13})); err == nil {
		t.Fatal("server unexpectedly accepted empty address")
	}
}
