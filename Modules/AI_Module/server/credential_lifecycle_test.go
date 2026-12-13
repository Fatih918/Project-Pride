package server

import (
	"testing"

	"pride-ai-module/credential"
	credentiallifecycle "pride-ai-module/credentiallifecycle"
	grpcsecurity "pride-ai-module/transport/grpc"
)

func TestCredentialLifecycleGRPCServerRequiresPolicyIssuedMTLSCredentials(t *testing.T) {
	service, err := credentiallifecycle.NewPayloadService(credential.NewService(credential.NewMemoryStore()))
	if err != nil { t.Fatal(err) }
	if _, err := NewCredentialLifecycleGRPCServer(service, "127.0.0.1:0", nil); err == nil {
		t.Fatal("server unexpectedly accepted missing mTLS credentials")
	}
	if _, err := NewCredentialLifecycleGRPCServer(service, "", nil); err == nil {
		t.Fatal("server unexpectedly accepted empty address")
	}
	if _, err := NewCredentialLifecycleGRPCServer(service, "0.0.0.0:50053", nil); err == nil {
		t.Fatal("server unexpectedly accepted a non-loopback address")
	}
	if _, err := NewCredentialLifecycleGRPCServer(service, "127.0.0.1:0", &grpcsecurity.LifecycleTransportCredentials{}); err == nil {
		t.Fatal("server unexpectedly accepted a zero-value transport policy")
	}
}
