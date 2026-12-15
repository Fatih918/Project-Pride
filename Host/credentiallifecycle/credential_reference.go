package credentiallifecycle

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"pride-host/credentialkeys"
	"pride-host/credentialledger"
)

var ErrCredentialReferenceGeneration = errors.New("credential reference generation failed")

const (
	credentialReferencePrefix           = "cred_"
	credentialReferenceRandomBytes      = 16
	credentialReferenceCollisionRetries = 4
)

// CredentialProvisioningSession is a Host-issued reference paired with its
// short-lived provisioning capability. The AI Module receives the reference
// from Host; it must not choose or infer ownership identifiers itself.
type CredentialProvisioningSession struct {
	Key credentialledger.Key
	ProvisioningSession
}

// BeginCredentialProvisioningIdempotent returns the same Host-issued
// credential reference for retries of the same authenticated workload request.
func (c *Coordinator) BeginCredentialProvisioningIdempotent(
	ctx context.Context,installationID,workloadID string,purpose uint32,ttl time.Duration,requestID string,
)(CredentialProvisioningSession,error){
	if ctx==nil || installationID=="" || workloadID=="" || purpose!=credentialkeys.PurposeAICredentialStorage || requestID=="" {
		return CredentialProvisioningSession{},ErrInvalidRequest
	}
	if err:=ctx.Err();err!=nil{return CredentialProvisioningSession{},err}
	if ttl<=0 || ttl>MaxProvisioningTTL{return CredentialProvisioningSession{},ErrInvalidProvisioningTTL}
	if c==nil{return CredentialProvisioningSession{},ErrInvalidDependency}
	for attempt:=0;attempt<credentialReferenceCollisionRetries;attempt++{
		raw:=make([]byte,credentialReferenceRandomBytes)
		if _,err:=rand.Read(raw);err!=nil{return CredentialProvisioningSession{},fmt.Errorf("%w: generate random reference: %v",ErrCredentialReferenceGeneration,err)}
		ref:=credentialReferencePrefix+hex.EncodeToString(raw)
		clear(raw)
		key:=credentialledger.Key{InstallationID:installationID,WorkloadID:workloadID,Purpose:purpose,CredentialRef:ref}
		session,err:=c.BeginProvisioningIdempotent(ctx,key,ttl,requestID)
		if errors.Is(err,credentialledger.ErrConflict){continue}
		if err!=nil{return CredentialProvisioningSession{},err}
		key.CredentialRef=session.CredentialRef
		key.CredentialRef=session.CredentialRef
		return CredentialProvisioningSession{Key:key,ProvisioningSession:session},nil
	}
	return CredentialProvisioningSession{},fmt.Errorf("%w: exhausted credential reference collision retries",ErrCredentialReferenceGeneration)
}

// BeginCredentialProvisioning creates a Host-generated credential reference
// and reserves its pending ownership record before returning the reference.
// Collisions are retried only when the ledger reports the exact tuple already
// exists. Other storage and validation errors fail closed.
func (c *Coordinator) BeginCredentialProvisioning(
	ctx context.Context,
	installationID string,
	workloadID string,
	purpose uint32,
	ttl time.Duration,
) (CredentialProvisioningSession, error) {
	if ctx == nil {
		return CredentialProvisioningSession{}, ErrInvalidRequest
	}
	if err := ctx.Err(); err != nil {
		return CredentialProvisioningSession{}, err
	}
	if installationID == "" || workloadID == "" || purpose != credentialkeys.PurposeAICredentialStorage {
		return CredentialProvisioningSession{}, ErrInvalidRequest
	}
	if ttl <= 0 || ttl > MaxProvisioningTTL {
		return CredentialProvisioningSession{}, ErrInvalidProvisioningTTL
	}
	if c == nil {
		return CredentialProvisioningSession{}, ErrInvalidDependency
	}

	for attempt := 0; attempt < credentialReferenceCollisionRetries; attempt++ {
		raw := make([]byte, credentialReferenceRandomBytes)
		if _, err := rand.Read(raw); err != nil {
			return CredentialProvisioningSession{}, fmt.Errorf("%w: generate random reference: %v", ErrCredentialReferenceGeneration, err)
		}
		ref := credentialReferencePrefix + hex.EncodeToString(raw)
		clear(raw)

		key := credentialledger.Key{
			InstallationID: installationID,
			WorkloadID:     workloadID,
			Purpose:        purpose,
			CredentialRef:  ref,
		}
		session, err := c.BeginProvisioning(ctx, key, ttl)
		if errors.Is(err, credentialledger.ErrConflict) {
			continue
		}
		if err != nil {
			return CredentialProvisioningSession{}, err
		}
		return CredentialProvisioningSession{
			Key:                 key,
			ProvisioningSession: session,
		}, nil
	}
	return CredentialProvisioningSession{}, fmt.Errorf("%w: exhausted collision retries", ErrCredentialReferenceGeneration)
}
