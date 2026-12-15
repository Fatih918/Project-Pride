package credential

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
)

var (
	ErrCredentialProvisioningUnavailable = errors.New("Host credential provisioning is unavailable")
	ErrInvalidCredentialProvisioningSession = errors.New("Host returned an invalid credential provisioning session")
	ErrCredentialProvisioningRecoveryRequired = errors.New("credential provisioning recovery is required")
)

const DefaultCredentialProvisioningTTL = 10 * time.Minute

type CredentialProvisioningSession struct {
	CredentialRef string
	Handle string
	ExpiresAt time.Time
}

type CredentialProvisioningState string

const (
	CredentialProvisioningPending CredentialProvisioningState = "pending"
	CredentialProvisioningActive CredentialProvisioningState = "active"
	CredentialProvisioningRevoking CredentialProvisioningState = "revoking"
	CredentialProvisioningRevoked CredentialProvisioningState = "revoked"
)

type CredentialProvisioningStatusReader interface {
	GetCredentialProvisioningStatus(context.Context, string) (CredentialProvisioningState, error)
}

// CredentialProvisioner is the narrow AI Module client contract for Host
// reference issuance, activation, status resolution and revocation.
type CredentialProvisioner interface {
	BeginCredentialProvisioning(ctx context.Context, ttl time.Duration) (CredentialProvisioningSession, error)
	ActivateCredentialProvisioning(ctx context.Context, credentialRef, handle string) error
	RevokeCredential(ctx context.Context, credentialRef string) error
}

type ProvisioningPayloadWriter interface {
	CreateForProvisioning(ctx context.Context, ref string, secret, dek []byte, handle, operationID string) error
}

type provisioningPayloadVerifier interface {
	VerifyPayload(context.Context, string) error
}

// CredentialProvisioningService coordinates a bounded provisioning attempt.
// Host owns lifecycle authority; the Module owns encrypted payload storage and
// a metadata-only recovery journal.
type CredentialProvisioningService struct {
	host CredentialProvisioner
	store ProvisioningPayloadWriter
	journal ProvisioningJournal
	ttl time.Duration
	random io.Reader
}

func NewCredentialProvisioningService(host CredentialProvisioner, store ProvisioningPayloadWriter, ttl time.Duration) (*CredentialProvisioningService, error) {
	return newCredentialProvisioningService(host,store,nil,ttl)
}

func NewCredentialProvisioningServiceWithJournal(host CredentialProvisioner, store ProvisioningPayloadWriter, journal ProvisioningJournal, ttl time.Duration) (*CredentialProvisioningService,error) {
	if journal==nil{return nil,ErrProvisioningJournalUnavailable}
	return newCredentialProvisioningService(host,store,journal,ttl)
}

func newCredentialProvisioningService(host CredentialProvisioner,store ProvisioningPayloadWriter,journal ProvisioningJournal,ttl time.Duration)(*CredentialProvisioningService,error){
	if host==nil || store==nil || ttl<=0 || ttl>DefaultCredentialProvisioningTTL || ttl%time.Second!=0 {
		return nil,ErrCredentialProvisioningUnavailable
	}
	return &CredentialProvisioningService{host:host,store:store,journal:journal,ttl:ttl,random:rand.Reader},nil
}

func (s *CredentialProvisioningService) Create(ctx context.Context,secret []byte)(string,error){
	if ctx==nil{return "",fmt.Errorf("%w: context must not be nil",ErrInvalidCredentialEnvelope)}
	if err:=ctx.Err();err!=nil{return "",err}
	if s==nil || s.host==nil || s.store==nil || len(secret)==0{return "",ErrCredentialProvisioningUnavailable}

	session,err:=s.host.BeginCredentialProvisioning(ctx,s.ttl)
	if err!=nil{return "",fmt.Errorf("begin Host credential provisioning: %w",err)}
	if session.CredentialRef=="" || session.Handle=="" || !session.ExpiresAt.After(time.Now()){
		return session.CredentialRef,ErrInvalidCredentialProvisioningSession
	}
	if s.journal!=nil {
		if err:=s.journal.RecordPending(ctx,session.CredentialRef);err!=nil {
			cleanupErr:=s.host.RevokeCredential(context.Background(),session.CredentialRef)
			return session.CredentialRef,errors.Join(fmt.Errorf("record credential provisioning recovery state: %w",err),cleanupErr)
		}
	}

	dek:=make([]byte,credentialEnvelopeV1DEKSize)
	defer clear(dek)
	if _,err:=io.ReadFull(s.random,dek);err!=nil{
		return session.CredentialRef,fmt.Errorf("generate transient credential DEK: %w",err)
	}
	operationID:=uuid.NewString()
	if err:=s.store.CreateForProvisioning(ctx,session.CredentialRef,secret,dek,session.Handle,operationID);err!=nil{
		cleanupErr:=s.cleanupPending(context.Background(),session.CredentialRef)
		return session.CredentialRef,errors.Join(fmt.Errorf("store Host-provisioned credential payload: %w",err),cleanupErr)
	}
	if s.journal!=nil {
		if err:=s.journal.MarkPayloadPersisted(ctx,session.CredentialRef);err!=nil{
			cleanupErr:=s.cleanupPending(context.Background(),session.CredentialRef)
			return session.CredentialRef,errors.Join(fmt.Errorf("record persisted credential payload: %w",err),cleanupErr)
		}
	}
	if err:=s.host.ActivateCredentialProvisioning(ctx,session.CredentialRef,session.Handle);err!=nil{
		if reader,ok:=s.host.(CredentialProvisioningStatusReader);ok && ctx.Err()==nil{
			state,statusErr:=reader.GetCredentialProvisioningStatus(ctx,session.CredentialRef)
			if statusErr==nil && state==CredentialProvisioningActive {
				if s.journal!=nil {
					if completeErr:=s.journal.Complete(ctx,session.CredentialRef);completeErr!=nil{
						return session.CredentialRef,fmt.Errorf("Host activated credential but recovery journal completion failed: %w",completeErr)
					}
				}
				return session.CredentialRef,nil
			}
			if statusErr==nil && (state==CredentialProvisioningRevoking || state==CredentialProvisioningRevoked) {
				if s.journal!=nil && state==CredentialProvisioningRevoked { _=s.journal.Complete(context.Background(),session.CredentialRef) }
				return session.CredentialRef,fmt.Errorf("%w: Host reports %s after activation failure: %v",ErrCredentialProvisioningRecoveryRequired,state,err)
			}
			if statusErr!=nil { err=errors.Join(err,fmt.Errorf("query Host credential status: %w",statusErr)) }
		}
		return session.CredentialRef,fmt.Errorf("%w: activate Host credential ownership: %w",ErrCredentialProvisioningRecoveryRequired,err)
	}
	if s.journal!=nil {
		if err:=s.journal.Complete(ctx,session.CredentialRef);err!=nil{
			return session.CredentialRef,fmt.Errorf("Host activated credential but recovery journal completion failed: %w",err)
		}
	}
	return session.CredentialRef,nil
}

// Recover reconciles every durable in-flight record against Host's authoritative
// lifecycle state. It is intended to run before configuration or provider
// execution is accepted after startup.
func (s *CredentialProvisioningService) Recover(ctx context.Context) error {
	if ctx==nil || s==nil || s.journal==nil || s.host==nil{return ErrProvisioningJournalUnavailable}
	reader,ok:=s.host.(CredentialProvisioningStatusReader)
	if !ok{return ErrCredentialProvisioningUnavailable}
	verifier,ok:=s.store.(provisioningPayloadVerifier)
	if !ok{return ErrCredentialProvisioningUnavailable}
	records,err:=s.journal.Incomplete(ctx)
	if err!=nil{return err}
	var failures []error
	for _,record:=range records{
		if err:=ctx.Err();err!=nil{return errors.Join(append(failures,err)...)}
		state,err:=reader.GetCredentialProvisioningStatus(ctx,record.CredentialRef)
		if err!=nil{failures=append(failures,fmt.Errorf("query Host status for credential %q: %w",record.CredentialRef,err));continue}
		switch state{
		case CredentialProvisioningActive:
			if err:=verifier.VerifyPayload(ctx,record.CredentialRef);err!=nil{
				revokeErr:=s.host.RevokeCredential(context.Background(),record.CredentialRef)
				failures=append(failures,errors.Join(fmt.Errorf("active credential %q has no valid durable payload: %w",record.CredentialRef,err),revokeErr))
				continue
			}
			if err:=s.journal.Complete(ctx,record.CredentialRef);err!=nil{failures=append(failures,err)}
		case CredentialProvisioningPending,CredentialProvisioningRevoking:
			if err:=s.host.RevokeCredential(ctx,record.CredentialRef);err!=nil{failures=append(failures,fmt.Errorf("revoke incomplete credential %q: %w",record.CredentialRef,err));continue}
			finalState,err:=reader.GetCredentialProvisioningStatus(ctx,record.CredentialRef)
			if err!=nil {
				failures=append(failures,fmt.Errorf("query final Host state for credential %q: %w",record.CredentialRef,err));continue
			}
			if finalState!=CredentialProvisioningRevoked {
				failures=append(failures,fmt.Errorf("credential %q did not reach revoked state (state=%s)",record.CredentialRef,finalState));continue
			}
			if err:=s.journal.Complete(ctx,record.CredentialRef);err!=nil{failures=append(failures,err)}
		case CredentialProvisioningRevoked:
			if err:=s.journal.Complete(ctx,record.CredentialRef);err!=nil{failures=append(failures,err)}
		default:
			failures=append(failures,fmt.Errorf("credential %q has unknown Host lifecycle state %q",record.CredentialRef,state))
		}
	}
	return errors.Join(failures...)
}

func (s *CredentialProvisioningService) cleanupPending(ctx context.Context,ref string) error {
	if err:=s.host.RevokeCredential(ctx,ref);err!=nil{return err}
	if s.journal!=nil{return s.journal.Complete(ctx,ref)}
	return nil
}

// RevokeCredential delegates cleanup to Host and removes the local recovery
// marker only after Host confirms the revocation lifecycle completed.
func (s *CredentialProvisioningService) RevokeCredential(ctx context.Context,ref string)error{
	if ctx==nil{return ErrInvalidCredentialProvisioningSession}
	if err:=ctx.Err();err!=nil{return err}
	if s==nil || s.host==nil{return ErrCredentialProvisioningUnavailable}
	if err:=validateCredentialRef(ref);err!=nil{return ErrInvalidCredentialProvisioningSession}
	if err:=s.host.RevokeCredential(ctx,ref);err!=nil{return err}
	if s.journal!=nil{return s.journal.Complete(ctx,ref)}
	return nil
}
