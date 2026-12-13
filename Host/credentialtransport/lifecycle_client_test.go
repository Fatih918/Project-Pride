package credentialtransport

import (
	"context"
	"errors"
	"testing"

	"pride-host/credentialkeys"
	"pride-host/credentialledger"
	credentiallifecyclepb "pride-host/credentialtransport/gen/pride/credentials/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type lifecycleRPCStub struct { err error; calls int; ref string }
func (s *lifecycleRPCStub) DeleteCredentialPayload(_ context.Context, req *credentiallifecyclepb.DeleteCredentialPayloadRequest, _ ...grpc.CallOption) (*credentiallifecyclepb.DeleteCredentialPayloadResponse, error) {
	s.calls++
	if req != nil { s.ref = req.GetCredentialRef() }
	if s.err != nil { return nil, s.err }
	return &credentiallifecyclepb.DeleteCredentialPayloadResponse{}, nil
}

func TestValidateLifecycleClientConfigRequiresLoopbackAndExactServerIdentity(t *testing.T) {
	base := LifecycleClientConfig{
		Address:"127.0.0.1:50053", ServerName:"localhost",
		ServerSPIFFEID:"spiffe://pride.test/ai-module/lifecycle", HostSPIFFEID:"spiffe://pride.test/host/lifecycle",
		ClientCertFile:"/run/pride/host-client.crt", ClientKeyFile:"/run/pride/host-client.key",
		ServerCAFile:"/run/pride/ai-module-ca.pem",
	}
	if err := validateLifecycleClientConfig(base); err != nil { t.Fatalf("valid config rejected: %v",err) }
	cases := []LifecycleClientConfig{
		func() LifecycleClientConfig { c:=base; c.Address="0.0.0.0:50053"; return c }(),
		func() LifecycleClientConfig { c:=base; c.Address="localhost:50053"; return c }(),
		func() LifecycleClientConfig { c:=base; c.ServerSPIFFEID="spiffe://pride.test"; return c }(),
		func() LifecycleClientConfig { c:=base; c.ServerSPIFFEID="spiffe://pride.test/host?x=1"; return c }(),
		func() LifecycleClientConfig { c:=base; c.ServerName=""; return c }(),
		func() LifecycleClientConfig { c:=base; c.ClientKeyFile=""; return c }(),
	}
	for i, cfg := range cases {
		if err := validateLifecycleClientConfig(cfg); !errors.Is(err,ErrLifecycleClientConfig) {
			t.Errorf("case %d error = %v, want ErrLifecycleClientConfig",i,err)
		}
	}
}

func TestPayloadDeleterSendsOnlyValidatedCredentialReference(t *testing.T) {
	stub:=&lifecycleRPCStub{}
	deleter,err:=NewPayloadDeleter(stub)
	if err!=nil { t.Fatal(err) }
	key:=credentialledger.Key{
		InstallationID:"installation-1", WorkloadID:"ai-module",
		Purpose:credentialkeys.PurposeAICredentialStorage, CredentialRef:"cred_123",
	}
	if err:=deleter.DeleteCredential(context.Background(),key); err!=nil { t.Fatal(err) }
	if stub.calls!=1 || stub.ref!="cred_123" { t.Fatalf("unexpected RPC calls=%d ref=%q",stub.calls,stub.ref) }
}

func TestPayloadDeleterRejectsInvalidOwnershipKeyWithoutRPC(t *testing.T) {
	stub:=&lifecycleRPCStub{}
	deleter,_:=NewPayloadDeleter(stub)
	cases:=[]credentialledger.Key{
		{}, {InstallationID:"installation-1",WorkloadID:"ai-module",Purpose:credentialkeys.PurposeAICredentialStorage},
		{InstallationID:"installation-1",WorkloadID:"ai-module",Purpose:99,CredentialRef:"cred_123"},
		{InstallationID:"installation-1",WorkloadID:"ai-module",Purpose:credentialkeys.PurposeAICredentialStorage,CredentialRef:" cred_123"},
		{InstallationID:"installation-1",WorkloadID:"ai-module",Purpose:credentialkeys.PurposeAICredentialStorage,CredentialRef:"cred\x00bad"},
		{InstallationID:"installation-1",WorkloadID:"ai-module",Purpose:credentialkeys.PurposeAICredentialStorage,CredentialRef:string([]byte{0xff})},
		{InstallationID:string(make([]byte,257)),WorkloadID:"ai-module",Purpose:credentialkeys.PurposeAICredentialStorage,CredentialRef:"cred_123"},
	}
	for i,key:=range cases {
		if err:=deleter.DeleteCredential(context.Background(),key); !errors.Is(err,credentialledger.ErrInvalidRecord) {
			t.Errorf("case %d error=%v, want ErrInvalidRecord",i,err)
		}
	}
	if stub.calls!=0 { t.Fatalf("invalid keys caused %d RPC calls",stub.calls) }
}

func TestPayloadDeleterMapsRemoteErrors(t *testing.T) {
	tests:=[]struct{name string; code codes.Code; want error}{
		{"in-use",codes.FailedPrecondition,ErrPayloadInUse},
		{"invalid",codes.InvalidArgument,credentialledger.ErrInvalidRecord},
		{"unauthenticated",codes.Unauthenticated,ErrLifecycleRemoteAuth},
		{"permission-denied",codes.PermissionDenied,ErrLifecycleRemoteAuth},
		{"unavailable",codes.Unavailable,ErrLifecycleUnavailable},
		{"deadline",codes.DeadlineExceeded,context.DeadlineExceeded},
		{"canceled",codes.Canceled,context.Canceled},
	}
	for _,tt:=range tests { t.Run(tt.name,func(t *testing.T){
		stub:=&lifecycleRPCStub{err:status.Error(tt.code,"private remote detail")}
		deleter,_:=NewPayloadDeleter(stub)
		key:=credentialledger.Key{InstallationID:"installation-1",WorkloadID:"ai-module",Purpose:credentialkeys.PurposeAICredentialStorage,CredentialRef:"cred_123"}
		err:=deleter.DeleteCredential(context.Background(),key)
		if !errors.Is(err,tt.want) { t.Fatalf("error=%v, want %v",err,tt.want) }
		if err!=nil && err.Error()=="private remote detail" { t.Fatal("remote internal detail leaked") }
	}) }
}

func TestPayloadDeleterHonorsCanceledContextWithoutRPC(t *testing.T) {
	stub:=&lifecycleRPCStub{}
	deleter,_:=NewPayloadDeleter(stub)
	ctx,cancel:=context.WithCancel(context.Background()); cancel()
	key:=credentialledger.Key{InstallationID:"installation-1",WorkloadID:"ai-module",Purpose:credentialkeys.PurposeAICredentialStorage,CredentialRef:"cred_123"}
	if err:=deleter.DeleteCredential(ctx,key); !errors.Is(err,context.Canceled) { t.Fatalf("error=%v",err) }
	if stub.calls!=0 { t.Fatalf("canceled context dispatched %d RPC calls",stub.calls) }
}

func TestLifecycleClientConfigFromEnvRequiresAllExplicitValues(t *testing.T) {
	names := []string{LifecycleAddressEnv,LifecycleClientCertEnv,LifecycleClientKeyEnv,LifecycleServerCAEnv,LifecycleServerNameEnv,LifecycleServerSPIFFEEnv,LifecycleHostSPIFFEEnv}
	for _,name:=range names { t.Setenv(name,"") }
	if _,err:=LifecycleClientConfigFromEnv(); !errors.Is(err,ErrLifecycleClientConfig) {
		t.Fatalf("missing environment configuration error=%v",err)
	}
	t.Setenv(LifecycleAddressEnv,"127.0.0.1:50053")
	t.Setenv(LifecycleClientCertEnv,"/run/pride/host-client.crt")
	t.Setenv(LifecycleClientKeyEnv,"/run/pride/host-client.key")
	t.Setenv(LifecycleServerCAEnv,"/run/pride/ai-module-ca.pem")
	t.Setenv(LifecycleServerNameEnv,"localhost")
	t.Setenv(LifecycleServerSPIFFEEnv,"spiffe://pride.test/ai-module/lifecycle")
	t.Setenv(LifecycleHostSPIFFEEnv,"spiffe://pride.test/host/lifecycle")
	cfg,err:=LifecycleClientConfigFromEnv()
	if err!=nil { t.Fatalf("valid environment config rejected: %v",err) }
	if cfg.Address!="127.0.0.1:50053" || cfg.ServerSPIFFEID!="spiffe://pride.test/ai-module/lifecycle" || cfg.HostSPIFFEID!="spiffe://pride.test/host/lifecycle" {
		t.Fatalf("unexpected parsed config: %+v",cfg)
	}
}
