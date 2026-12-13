package credentialkeys

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"pride-host/keystore"
)

type memoryKeys struct { active string; records map[string][]byte; activeCalls, getCalls int }
func newMemoryKeys() *memoryKeys { return &memoryKeys{records: map[string][]byte{}} }
func (m *memoryKeys) Active(ctx context.Context) (keystore.Key,error) {
	m.activeCalls++
	if err:=ctx.Err(); err!=nil{return keystore.Key{},err}
	b,ok:=m.records[m.active]; if !ok{return keystore.Key{},keystore.ErrKeyNotFound}
	return keystore.Key{ID:m.active,Material:append([]byte(nil),b...)},nil
}
func (m *memoryKeys) Get(ctx context.Context,id string)(keystore.Key,error){
	m.getCalls++
	if err:=ctx.Err();err!=nil{return keystore.Key{},err}
	b,ok:=m.records[id];if !ok{return keystore.Key{},keystore.ErrKeyNotFound}
	return keystore.Key{ID:id,Material:append([]byte(nil),b...)},nil
}
func (m *memoryKeys) Rotate(ctx context.Context)(keystore.Key,error){
	if err:=ctx.Err();err!=nil{return keystore.Key{},err}
	m.active="aabbccdd00112233445566778899aabb"
	b:=bytes.Repeat([]byte{0x42},keystore.KeySize);m.records[m.active]=b
	return keystore.Key{ID:m.active,Material:append([]byte(nil),b...)},nil
}
type allowAuthorizer struct { err error; calls int }
func(a *allowAuthorizer)Authorize(ctx context.Context,p Principal,purpose uint32,ref string)error{a.calls++;return a.err}
func testPrincipal()Principal{return Principal{RegistrationID:"registration-1",InstallationID:"install-1",WorkloadID:"ai-module"}}
func setup(t *testing.T)(*Service,*memoryKeys,*allowAuthorizer){
	t.Helper();keys:=newMemoryKeys();if _,err:=keys.Rotate(context.Background());err!=nil{t.Fatal(err)}
	auth:=&allowAuthorizer{}
	s,err:=NewService(keys,auth);if err!=nil{t.Fatal(err)}
	return s,keys,auth
}
func wrapRequest(ref string,dek []byte)WrapRequest{return WrapRequest{Principal:testPrincipal(),Purpose:PurposeAICredentialStorage,CredentialRef:ref,EnvelopeVersion:EnvelopeVersionV1,CipherSuite:CipherSuiteAES256GCM,DEK:dek}}

func TestWrapAndUnwrapRoundTrip(t *testing.T){
	s,keys,auth:=setup(t);dek:=bytes.Repeat([]byte{0x7c},dekSize)
	wrapped,err:=s.Wrap(context.Background(),wrapRequest("credential-123",dek));if err!=nil{t.Fatal(err)}
	if wrapped.KeyID!=keys.active||len(wrapped.Nonce)!=nonceSize||len(wrapped.WrappedDEK)!=wrappedSize{t.Fatalf("invalid wrap response: %#v",wrapped)}
	got,err:=s.Unwrap(context.Background(),UnwrapRequest{Principal:testPrincipal(),Purpose:PurposeAICredentialStorage,CredentialRef:"credential-123",EnvelopeVersion:EnvelopeVersionV1,CipherSuite:CipherSuiteAES256GCM,KeyID:wrapped.KeyID,Nonce:wrapped.Nonce,WrappedDEK:wrapped.WrappedDEK})
	if err!=nil{t.Fatal(err)}
	if !bytes.Equal(got,dek){t.Fatal("unwrapped DEK mismatch")}
	clear(got)
	if auth.calls!=2{t.Fatalf("authorization calls=%d, want 2",auth.calls)}
}

func TestUnwrapRejectsCredentialReferenceSubstitution(t *testing.T){
	s,_,_:=setup(t);wrapped,err:=s.Wrap(context.Background(),wrapRequest("credential-A",bytes.Repeat([]byte{1},dekSize)));if err!=nil{t.Fatal(err)}
	_,err=s.Unwrap(context.Background(),UnwrapRequest{Principal:testPrincipal(),Purpose:PurposeAICredentialStorage,CredentialRef:"credential-B",EnvelopeVersion:1,CipherSuite:1,KeyID:wrapped.KeyID,Nonce:wrapped.Nonce,WrappedDEK:wrapped.WrappedDEK})
	if !errors.Is(err,ErrAuthenticationFailed){t.Fatalf("error=%v, want authentication failure",err)}
}

func TestUnwrapRejectsTamperedNonceAndCiphertext(t *testing.T){
	for _,mutate:=range []func(*WrapResponse){func(w *WrapResponse){w.Nonce[0]^=1},func(w *WrapResponse){w.WrappedDEK[0]^=1}}{
		s,_,_:=setup(t);w,err:=s.Wrap(context.Background(),wrapRequest("credential-A",bytes.Repeat([]byte{2},dekSize)));if err!=nil{t.Fatal(err)}
		mutate(&w)
		_,err=s.Unwrap(context.Background(),UnwrapRequest{Principal:testPrincipal(),Purpose:1,CredentialRef:"credential-A",EnvelopeVersion:1,CipherSuite:1,KeyID:w.KeyID,Nonce:w.Nonce,WrappedDEK:w.WrappedDEK})
		if !errors.Is(err,ErrAuthenticationFailed){t.Fatalf("error=%v, want authentication failure",err)}
	}
}

func TestAuthorizationRequiredBeforeKeyAccess(t *testing.T){
	s,keys,auth:=setup(t);auth.err=errors.New("denied")
	_,err:=s.Wrap(context.Background(),wrapRequest("credential-A",bytes.Repeat([]byte{3},dekSize)))
	if !errors.Is(err,ErrNotAuthorized){t.Fatalf("error=%v, want not authorized",err)}
	if keys.activeCalls!=0{t.Fatalf("keystore accessed %d times after authorization denial",keys.activeCalls)}
}

func TestRejectsUnsupportedPurposeSuiteAndMalformedDEK(t *testing.T){
	s,_,_:=setup(t)
	req:=wrapRequest("credential-A",bytes.Repeat([]byte{1},dekSize));req.Purpose=99
	if _,err:=s.Wrap(context.Background(),req);!errors.Is(err,ErrInvalidRequest){t.Fatalf("purpose error=%v",err)}
	req=wrapRequest("credential-A",bytes.Repeat([]byte{1},dekSize));req.CipherSuite=99
	if _,err:=s.Wrap(context.Background(),req);!errors.Is(err,ErrUnsupportedEnvelope){t.Fatalf("suite error=%v",err)}
	req=wrapRequest("credential-A",[]byte{1})
	if _,err:=s.Wrap(context.Background(),req);!errors.Is(err,ErrInvalidRequest){t.Fatalf("DEK error=%v",err)}
}

func TestAADMatchesCredentialKeyServiceV1Encoding(t *testing.T){
	got:=wrappingAAD(1,1,"key-1","cred")
	const wantHex="50524944452d43524544454e5449414c2d4b454b2d5752415000010100056b65792d31000463726564"
	const hexDigits="0123456789abcdef"
	encoded:=make([]byte,len(got)*2)
	for i,b:=range got{encoded[i*2]=hexDigits[b>>4];encoded[i*2+1]=hexDigits[b&15]}
	if string(encoded)!=wantHex{t.Fatalf("AAD=%s, want %s",encoded,wantHex)}
}

func TestCanceledContextDoesNotAuthorizeOrAccessKeys(t *testing.T){
	s,keys,auth:=setup(t);ctx,cancel:=context.WithCancel(context.Background());cancel()
	if _,err:=s.Wrap(ctx,wrapRequest("credential-A",bytes.Repeat([]byte{1},dekSize)));!errors.Is(err,context.Canceled){t.Fatalf("error=%v",err)}
	if auth.calls!=0||keys.activeCalls!=0{t.Fatal("canceled request reached authorization or keystore")}
}

func TestConstructorRejectsMissingDependencies(t *testing.T){
	if _,err:=NewService(nil,&allowAuthorizer{});err==nil{t.Fatal("expected nil keystore rejection")}
	if _,err:=NewService(newMemoryKeys(),nil);err==nil{t.Fatal("expected nil authorizer rejection")}
}
