package server

import (
	"testing"

	"pride-ai-module/credential"
	credentiallifecycle "pride-ai-module/credentiallifecycle"
)

func TestCredentialLifecycleGRPCServerRequiresMTLSCredentials(t *testing.T) {
	service, err := credentiallifecycle.NewPayloadService(credential.NewService(credential.NewMemoryStore()))
	if err != nil { t.Fatal(err) }
	if _, err := NewCredentialLifecycleGRPCServer(service, "127.0.0.1:0", nil); err == nil {
		t.Fatal("server unexpectedly accepted nil transport credentials")
	}
	if _, err := NewCredentialLifecycleGRPCServer(service, "", testTransportCredentials{}); err == nil {
		t.Fatal("server unexpectedly accepted empty address")
	}
}

type testTransportCredentials struct{}
func (testTransportCredentials) ClientHandshake(ctx context.Context, authority string, conn net.Conn) (net.Conn, credentials.AuthInfo, error) { return nil,nil,errors.New("not implemented") }
func (testTransportCredentials) ServerHandshake(conn net.Conn) (net.Conn, credentials.AuthInfo, error) { return nil,nil,errors.New("not implemented") }
func (testTransportCredentials) Info() credentials.ProtocolInfo { return credentials.ProtocolInfo{SecurityProtocol:"test"} }
func (testTransportCredentials) Clone() credentials.TransportCredentials { return testTransportCredentials{} }
func (testTransportCredentials) OverrideServerName(string) error { return nil }
