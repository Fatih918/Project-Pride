package credentialtransport

import (
	"context"
	"crypto/tls"
	"errors"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"sync/atomic"
	"time"

	credentiallifecyclepb "pride-host/credentialtransport/gen/pride/credentials/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

const (
	testHostSPIFFE = "spiffe://pride.test/host/credential-lifecycle"
	testModuleSPIFFE = "spiffe://pride.test/ai-module/credential-lifecycle"
)

type lifecycleTestRPCServer struct {
	credentiallifecyclepb.UnimplementedCredentialLifecycleServiceServer
	calls atomic.Int32
}
func (s *lifecycleTestRPCServer) DeleteCredentialPayload(context.Context, *credentiallifecyclepb.DeleteCredentialPayloadRequest) (*credentiallifecyclepb.DeleteCredentialPayloadResponse, error) {
	s.calls.Add(1)
	return &credentiallifecyclepb.DeleteCredentialPayloadResponse{}, nil
}

func TestLifecycleClientEstablishesMutualTLSAndPinsBothSPIFFEIdentities(t *testing.T) {
	caCert, caKey, caPEM := makeTestCA(t)
	serverCert, serverKey := issueTestCertificate(t, caCert, caKey, testModuleSPIFFE, []string{"localhost"}, x509.ExtKeyUsageServerAuth)
	hostCert, hostKey := issueTestCertificate(t, caCert, caKey, testHostSPIFFE, nil, x509.ExtKeyUsageClientAuth)

	dir := t.TempDir()
	serverCertFile := writeTestFile(t, dir, "module.crt", pem.EncodeToMemory(&pem.Block{Type:"CERTIFICATE",Bytes:serverCert}))
	serverKeyFile := writeTestFile(t, dir, "module.key", pem.EncodeToMemory(&pem.Block{Type:"EC PRIVATE KEY",Bytes:mustMarshalECKey(t,serverKey)}))
	hostCertFile := writeTestFile(t, dir, "host.crt", pem.EncodeToMemory(&pem.Block{Type:"CERTIFICATE",Bytes:hostCert}))
	hostKeyFile := writeTestFile(t, dir, "host.key", pem.EncodeToMemory(&pem.Block{Type:"EC PRIVATE KEY",Bytes:mustMarshalECKey(t,hostKey)}))
	caFile := writeTestFile(t, dir, "ca.pem", caPEM)

	clientCAPool := x509.NewCertPool()
	clientCAPool.AddCert(caCert)
	serverTLS := &tls.Config{
		MinVersion:tls.VersionTLS13,
		Certificates:[]tls.Certificate{mustLoadPair(t,serverCertFile,serverKeyFile)},
		ClientAuth:tls.RequireAndVerifyClientCert,
		ClientCAs:clientCAPool,
		VerifyConnection:func(state tls.ConnectionState) error {
			if len(state.PeerCertificates)==0 { return errors.New("client cert missing") }
			for _,uri:=range state.PeerCertificates[0].URIs { if uri.String()==testHostSPIFFE { return nil } }
			return errors.New("wrong Host SPIFFE identity")
		},
	}
	listener,err:=net.Listen("tcp","127.0.0.1:0")
	if err!=nil { t.Fatal(err) }
	defer listener.Close()
	rpcServer:=grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)))
	handler:=&lifecycleTestRPCServer{}
	credentiallifecyclepb.RegisterCredentialLifecycleServiceServer(rpcServer,handler)
	go func(){ _=rpcServer.Serve(listener) }()
	defer rpcServer.Stop()

	ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second)
	defer cancel()
	client,err:=NewLifecycleClient(ctx,LifecycleClientConfig{
		Address:listener.Addr().String(),ServerName:"localhost",ServerSPIFFEID:testModuleSPIFFE,HostSPIFFEID:testHostSPIFFE,
		ClientCertFile:hostCertFile,ClientKeyFile:hostKeyFile,ServerCAFile:caFile,
	})
	if err!=nil { t.Fatalf("establish mTLS client: %v",err) }
	defer client.Close()
	if err:=client.DeleteCredentialPayload(ctx,"cred_tls_test"); err!=nil { t.Fatalf("authenticated delete RPC: %v",err) }
	if got:=handler.calls.Load(); got!=1 { t.Fatalf("server received %d calls, want 1",got) }
}

func TestLifecycleClientRejectsWrongServerSPIFFEIdentity(t *testing.T) {
	caCert,caKey,caPEM:=makeTestCA(t)
	serverCert,serverKey:=issueTestCertificate(t,caCert,caKey,testModuleSPIFFE,[]string{"localhost"},x509.ExtKeyUsageServerAuth)
	hostCert,hostKey:=issueTestCertificate(t,caCert,caKey,testHostSPIFFE,nil,x509.ExtKeyUsageClientAuth)
	dir:=t.TempDir()
	serverCertFile:=writeTestFile(t,dir,"module.crt",pem.EncodeToMemory(&pem.Block{Type:"CERTIFICATE",Bytes:serverCert}))
	serverKeyFile:=writeTestFile(t,dir,"module.key",pem.EncodeToMemory(&pem.Block{Type:"EC PRIVATE KEY",Bytes:mustMarshalECKey(t,serverKey)}))
	hostCertFile:=writeTestFile(t,dir,"host.crt",pem.EncodeToMemory(&pem.Block{Type:"CERTIFICATE",Bytes:hostCert}))
	hostKeyFile:=writeTestFile(t,dir,"host.key",pem.EncodeToMemory(&pem.Block{Type:"EC PRIVATE KEY",Bytes:mustMarshalECKey(t,hostKey)}))
	caFile:=writeTestFile(t,dir,"ca.pem",caPEM)
	clientCAPool:=x509.NewCertPool(); clientCAPool.AddCert(caCert)
	serverTLS:=&tls.Config{MinVersion:tls.VersionTLS13,Certificates:[]tls.Certificate{mustLoadPair(t,serverCertFile,serverKeyFile)},ClientAuth:tls.RequireAndVerifyClientCert,ClientCAs:clientCAPool}
	listener,err:=net.Listen("tcp","127.0.0.1:0"); if err!=nil { t.Fatal(err) }; defer listener.Close()
	rpcServer:=grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)))
	credentiallifecyclepb.RegisterCredentialLifecycleServiceServer(rpcServer,&lifecycleTestRPCServer{})
	go func(){ _=rpcServer.Serve(listener) }(); defer rpcServer.Stop()

	ctx,cancel:=context.WithTimeout(context.Background(),700*time.Millisecond); defer cancel()
	_,err=NewLifecycleClient(ctx,LifecycleClientConfig{
		Address:listener.Addr().String(),ServerName:"localhost",ServerSPIFFEID:"spiffe://pride.test/ai-module/not-authorized",HostSPIFFEID:testHostSPIFFE,
		ClientCertFile:hostCertFile,ClientKeyFile:hostKeyFile,ServerCAFile:caFile,
	})
	if err==nil { t.Fatal("client accepted a server with the wrong SPIFFE identity") }
}

func makeTestCA(t *testing.T) (*x509.Certificate,*ecdsa.PrivateKey,[]byte) {
	t.Helper()
	key,err:=ecdsa.GenerateKey(elliptic.P256(),rand.Reader); if err!=nil { t.Fatal(err) }
	template:=&x509.Certificate{SerialNumber:big.NewInt(1),Subject:pkix.Name{CommonName:"PRIDE test CA"},NotBefore:time.Now().Add(-time.Minute),NotAfter:time.Now().Add(time.Hour),IsCA:true,BasicConstraintsValid:true,KeyUsage:x509.KeyUsageCertSign|x509.KeyUsageDigitalSignature}
	der,err:=x509.CreateCertificate(rand.Reader,template,template,&key.PublicKey,key); if err!=nil { t.Fatal(err) }
	cert,err:=x509.ParseCertificate(der); if err!=nil { t.Fatal(err) }
	return cert,key,pem.EncodeToMemory(&pem.Block{Type:"CERTIFICATE",Bytes:der})
}

func issueTestCertificate(t *testing.T,ca *x509.Certificate,caKey *ecdsa.PrivateKey,spiffe string,dnsNames []string,usage x509.ExtKeyUsage) ([]byte,*ecdsa.PrivateKey) {
	t.Helper()
	key,err:=ecdsa.GenerateKey(elliptic.P256(),rand.Reader); if err!=nil { t.Fatal(err) }
	uri,err:=url.Parse(spiffe); if err!=nil { t.Fatal(err) }
	template:=&x509.Certificate{SerialNumber:big.NewInt(time.Now().UnixNano()),Subject:pkix.Name{CommonName:spiffe},NotBefore:time.Now().Add(-time.Minute),NotAfter:time.Now().Add(time.Hour),DNSNames:dnsNames,URIs:[]*url.URL{uri},KeyUsage:x509.KeyUsageDigitalSignature,ExtKeyUsage:[]x509.ExtKeyUsage{usage}}
	der,err:=x509.CreateCertificate(rand.Reader,template,ca,&key.PublicKey,caKey); if err!=nil { t.Fatal(err) }
	return der,key
}

func mustMarshalECKey(t *testing.T,key *ecdsa.PrivateKey) []byte {
	t.Helper()
	der,err:=x509.MarshalECPrivateKey(key); if err!=nil { t.Fatal(err) }; return der
}
func mustLoadPair(t *testing.T,certFile,keyFile string) tls.Certificate {
	t.Helper()
	pair,err:=tls.LoadX509KeyPair(certFile,keyFile); if err!=nil { t.Fatal(err) }; return pair
}
func writeTestFile(t *testing.T,dir,name string,data []byte) string {
	t.Helper()
	path:=filepath.Join(dir,name)
	if err:=os.WriteFile(path,data,0o600); err!=nil { t.Fatal(err) }
	return path
}

func TestLifecycleClientRejectsWrongHostCertificateSPIFFEIdentityBeforeDial(t *testing.T) {
	caCert,caKey,caPEM:=makeTestCA(t)
	hostCert,hostKey:=issueTestCertificate(t,caCert,caKey,"spiffe://pride.test/host/not-authorized",nil,x509.ExtKeyUsageClientAuth)
	dir:=t.TempDir()
	hostCertFile:=writeTestFile(t,dir,"host.crt",pem.EncodeToMemory(&pem.Block{Type:"CERTIFICATE",Bytes:hostCert}))
	hostKeyFile:=writeTestFile(t,dir,"host.key",pem.EncodeToMemory(&pem.Block{Type:"EC PRIVATE KEY",Bytes:mustMarshalECKey(t,hostKey)}))
	caFile:=writeTestFile(t,dir,"ca.pem",caPEM)
	ctx,cancel:=context.WithTimeout(context.Background(),time.Second); defer cancel()
	_,err:=NewLifecycleClient(ctx,LifecycleClientConfig{
		Address:"127.0.0.1:1",ServerName:"localhost",ServerSPIFFEID:testModuleSPIFFE,HostSPIFFEID:testHostSPIFFE,
		ClientCertFile:hostCertFile,ClientKeyFile:hostKeyFile,ServerCAFile:caFile,
	})
	if err==nil { t.Fatal("client accepted a Host certificate with the wrong SPIFFE identity") }
	if !errors.Is(err,ErrLifecycleClientConfig) { t.Fatalf("error=%v, want ErrLifecycleClientConfig",err) }
}
