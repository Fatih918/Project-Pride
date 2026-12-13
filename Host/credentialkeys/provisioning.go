package credentialkeys

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"pride-host/keystore"
)

// ProvisioningAuthorizer is implemented by the Host lifecycle coordinator.
// The callback runs only while the exact pending attempt is validated and
// serialized against activation, revocation, and recovery.
type ProvisioningAuthorizer interface {
	ExecuteProvisioningWrap(
		ctx context.Context,
		installationID string,
		workloadID string,
		purpose uint32,
		credentialRef string,
		handle string,
		operationID string,
		fingerprint [32]byte,
		execute func() error,
	) error
}

// ProvisioningService exposes the narrowly scoped initial-DEK wrapping path.
// It intentionally has no Unwrap method and does not change normal grants.
type ProvisioningService struct {
	keys *Service
	authorizer ProvisioningAuthorizer
}

func NewProvisioningService(keys keystore.Store, authorizer ProvisioningAuthorizer) (*ProvisioningService, error) {
	if keys == nil || authorizer == nil {
		return nil, errors.New("keystore and provisioning authorizer are required")
	}
	base, err := NewService(keys, denyAllAuthorizer{})
	if err != nil { return nil, err }
	return &ProvisioningService{keys: base, authorizer: authorizer}, nil
}

type denyAllAuthorizer struct{}
func (denyAllAuthorizer) Authorize(context.Context, Principal, uint32, string) error {
	return ErrNotAuthorized
}

type ProvisioningWrapRequest struct {
	Principal Principal
	Purpose uint32
	CredentialRef string
	EnvelopeVersion uint32
	CipherSuite uint32
	ProvisioningHandle string
	OperationID string
	DEK []byte
}

// WrapForProvisioning wraps the initial DEK for one exact pending ownership
// record. Idempotent retries must reuse both OperationID and identical request
// content. Different content under the same operation ID is rejected by Host.
func (s *ProvisioningService) WrapForProvisioning(ctx context.Context, req ProvisioningWrapRequest) (WrapResponse, error) {
	if s == nil || s.keys == nil || s.authorizer == nil { return WrapResponse{}, ErrInvalidRequest }
	if err := validateCommon(ctx, req.Principal, req.Purpose, req.CredentialRef, req.EnvelopeVersion, req.CipherSuite); err != nil {
		return WrapResponse{}, err
	}
	if len(req.DEK) != dekSize || req.ProvisioningHandle == "" || !validOperationID(req.OperationID) {
		return WrapResponse{}, fmt.Errorf("%w: malformed provisioning wrap request", ErrInvalidRequest)
	}
	fingerprint := provisioningFingerprint(req)
	var response WrapResponse
	err := s.authorizer.ExecuteProvisioningWrap(ctx,
		req.Principal.InstallationID, req.Principal.WorkloadID, req.Purpose,
		req.CredentialRef, req.ProvisioningHandle, req.OperationID, fingerprint,
		func() error {
			key, err := s.keys.keys.Active(ctx)
			if err != nil { return fmt.Errorf("%w: load active KEK: %v", ErrKeyUnavailable, err) }
			defer clear(key.Material)
			if len(key.Material) != keystore.KeySize || !validKeyID(key.ID) {
				return fmt.Errorf("%w: active KEK record is malformed", ErrKeyUnavailable)
			}
			nonce := make([]byte, nonceSize)
			if _, err := io.ReadFull(s.keys.random, nonce); err != nil {
				return fmt.Errorf("generate wrapping nonce: %w", err)
			}
			aead, err := newAEAD(key.Material)
			if err != nil { return err }
			ciphertext := aead.Seal(nil, nonce, req.DEK, wrappingAAD(req.EnvelopeVersion, req.CipherSuite, key.ID, req.CredentialRef))
			if len(ciphertext) != wrappedSize {
				clear(ciphertext)
				return errors.New("internal wrapped DEK size invariant failed")
			}
			response = WrapResponse{KeyID: key.ID, Nonce: nonce, WrappedDEK: ciphertext}
			return nil
		})
	if err != nil { return WrapResponse{}, err }
	return response, nil
}

func validOperationID(value string) bool {
	if len(value) < 1 || len(value) > 128 { return false }
	for _, r := range value {
		if r < 0x21 || r > 0x7e { return false }
	}
	return true
}

func provisioningFingerprint(req ProvisioningWrapRequest) [32]byte {
	var b bytes.Buffer
	writeFingerprintField(&b, req.Principal.RegistrationID)
	writeFingerprintField(&b, req.Principal.InstallationID)
	writeFingerprintField(&b, req.Principal.WorkloadID)
	_ = binary.Write(&b, binary.BigEndian, req.Purpose)
	writeFingerprintField(&b, req.CredentialRef)
	_ = binary.Write(&b, binary.BigEndian, req.EnvelopeVersion)
	_ = binary.Write(&b, binary.BigEndian, req.CipherSuite)
	dekDigest := sha256.Sum256(req.DEK)
	writeFingerprintField(&b, dekDigest[:])
	return sha256.Sum256(b.Bytes())
}

func writeFingerprintField(b *bytes.Buffer, value interface{}) {
	switch v := value.(type) {
	case string:
		_ = binary.Write(b, binary.BigEndian, uint32(len(v)))
		_, _ = b.WriteString(v)
	case []byte:
		_ = binary.Write(b, binary.BigEndian, uint32(len(v)))
		_, _ = b.Write(v)
	}
}
