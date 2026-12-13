// Package credentialkeys implements the Host-owned CredentialKeyService v1
// cryptographic operations. Transport authentication is supplied by a trusted
// Host IPC adapter; authorization is mandatory for every operation.
package credentialkeys

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"pride-host/keystore"
)

const (
	EnvelopeVersionV1 uint32 = 1
	CipherSuiteAES256GCM uint32 = 1
	PurposeAICredentialStorage uint32 = 1
	dekSize = 32
	nonceSize = 12
	wrappedSize = 48
)

var (
	ErrInvalidRequest = errors.New("invalid credential key request")
	ErrUnsupportedEnvelope = errors.New("unsupported credential envelope")
	ErrKeyUnavailable = errors.New("credential key unavailable")
	ErrAuthenticationFailed = errors.New("credential DEK authentication failed")
	ErrNotAuthorized = errors.New("workload not authorized")
)

type Principal struct {
	RegistrationID string
	InstallationID string
	WorkloadID string
}

// Authorizer must derive authorization from Host-owned registration data.
// Principal is supplied only by the authenticated Host IPC adapter, never
// decoded from caller-controlled RPC fields.
type Authorizer interface {
	Authorize(ctx context.Context, principal Principal, purpose uint32, credentialRef string) error
}

type Service struct {
	keys keystore.Store
	auth Authorizer
	random io.Reader
}

type WrapRequest struct {
	Principal Principal
	Purpose uint32
	CredentialRef string
	EnvelopeVersion uint32
	CipherSuite uint32
	DEK []byte
}

type WrapResponse struct {
	KeyID string
	Nonce []byte
	WrappedDEK []byte
}

type UnwrapRequest struct {
	Principal Principal
	Purpose uint32
	CredentialRef string
	EnvelopeVersion uint32
	CipherSuite uint32
	KeyID string
	Nonce []byte
	WrappedDEK []byte
}

func NewService(keys keystore.Store, auth Authorizer) (*Service, error) {
	if keys == nil { return nil, errors.New("credential key store must not be nil") }
	if auth == nil { return nil, errors.New("credential key authorizer must not be nil") }
	return &Service{keys: keys, auth: auth, random: rand.Reader}, nil
}

func newServiceWithRandom(keys keystore.Store, auth Authorizer, random io.Reader) (*Service, error) {
	if keys == nil || auth == nil || random == nil { return nil, errors.New("keystore, authorizer, and random source are required") }
	return &Service{keys: keys, auth: auth, random: random}, nil
}

func (s *Service) Wrap(ctx context.Context, req WrapRequest) (WrapResponse, error) {
	if err := validateCommon(ctx, req.Principal, req.Purpose, req.CredentialRef, req.EnvelopeVersion, req.CipherSuite); err != nil { return WrapResponse{}, err }
	if len(req.DEK) != dekSize { return WrapResponse{}, fmt.Errorf("%w: DEK must be exactly 32 bytes", ErrInvalidRequest) }
	if err := s.auth.Authorize(ctx, req.Principal, req.Purpose, req.CredentialRef); err != nil { return WrapResponse{}, fmt.Errorf("%w: %v", ErrNotAuthorized, err) }

	key, err := s.keys.Active(ctx)
	if err != nil { return WrapResponse{}, fmt.Errorf("%w: load active KEK: %v", ErrKeyUnavailable, err) }
	defer clear(key.Material)
	if len(key.Material) != keystore.KeySize || !validKeyID(key.ID) { return WrapResponse{}, fmt.Errorf("%w: active KEK record is malformed", ErrKeyUnavailable) }

	nonce := make([]byte, nonceSize)
	if _, err := io.ReadFull(s.random, nonce); err != nil { return WrapResponse{}, fmt.Errorf("generate wrapping nonce: %w", err) }
	aead, err := newAEAD(key.Material)
	if err != nil { return WrapResponse{}, err }
	aad := wrappingAAD(req.EnvelopeVersion, req.CipherSuite, key.ID, req.CredentialRef)
	ciphertext := aead.Seal(nil, nonce, req.DEK, aad)
	if len(ciphertext) != wrappedSize { clear(ciphertext); return WrapResponse{}, errors.New("internal wrapped DEK size invariant failed") }
	return WrapResponse{KeyID:key.ID, Nonce:nonce, WrappedDEK:ciphertext}, nil
}

func (s *Service) Unwrap(ctx context.Context, req UnwrapRequest) ([]byte, error) {
	if err := validateCommon(ctx, req.Principal, req.Purpose, req.CredentialRef, req.EnvelopeVersion, req.CipherSuite); err != nil { return nil, err }
	if !validKeyID(req.KeyID) || len(req.Nonce) != nonceSize || len(req.WrappedDEK) != wrappedSize {
		return nil, fmt.Errorf("%w: malformed key ID, nonce, or wrapped DEK", ErrInvalidRequest)
	}
	if err := s.auth.Authorize(ctx, req.Principal, req.Purpose, req.CredentialRef); err != nil { return nil, fmt.Errorf("%w: %v", ErrNotAuthorized, err) }

	key, err := s.keys.Get(ctx, req.KeyID)
	if err != nil { return nil, fmt.Errorf("%w: load retained KEK: %v", ErrKeyUnavailable, err) }
	defer clear(key.Material)
	if key.ID != req.KeyID || len(key.Material) != keystore.KeySize { return nil, fmt.Errorf("%w: retained KEK record is malformed", ErrKeyUnavailable) }
	aead, err := newAEAD(key.Material)
	if err != nil { return nil, err }
	aad := wrappingAAD(req.EnvelopeVersion, req.CipherSuite, req.KeyID, req.CredentialRef)
	dek, err := aead.Open(nil, req.Nonce, req.WrappedDEK, aad)
	if err != nil { return nil, ErrAuthenticationFailed }
	if len(dek) != dekSize { clear(dek); return nil, ErrAuthenticationFailed }
	return dek, nil
}

func validateCommon(ctx context.Context, principal Principal, purpose uint32, credentialRef string, version, suite uint32) error {
	if err := ctx.Err(); err != nil { return err }
	if principal.RegistrationID == "" || principal.InstallationID == "" || principal.WorkloadID == "" {
		return fmt.Errorf("%w: authenticated workload principal is incomplete", ErrInvalidRequest)
	}
	if purpose != PurposeAICredentialStorage { return fmt.Errorf("%w: unsupported purpose", ErrInvalidRequest) }
	if version != EnvelopeVersionV1 || suite != CipherSuiteAES256GCM { return ErrUnsupportedEnvelope }
	if credentialRef == "" || !utf8.ValidString(credentialRef) || len([]byte(credentialRef)) > 65535 {
		return fmt.Errorf("%w: credential reference must be non-empty UTF-8 up to 65535 bytes", ErrInvalidRequest)
	}
	return nil
}

func validKeyID(id string) bool {
	if len(id) < 1 || len(id) > 255 { return false }
	for _, r := range id {
		if !(r >= 'A' && r <= 'Z') && !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && !strings.ContainsRune("._-", r) { return false }
	}
	return true
}

func wrappingAAD(version, suite uint32, keyID, credentialRef string) []byte {
	keyBytes, refBytes := []byte(keyID), []byte(credentialRef)
	out := make([]byte, 0, len("PRIDE-CREDENTIAL-KEK-WRAP")+1+1+1+2+len(keyBytes)+2+len(refBytes))
	out = append(out, "PRIDE-CREDENTIAL-KEK-WRAP"...)
	out = append(out, 0, byte(version), byte(suite))
	var length [2]byte
	binary.BigEndian.PutUint16(length[:], uint16(len(keyBytes)))
	out = append(out, length[:]...)
	out = append(out, keyBytes...)
	binary.BigEndian.PutUint16(length[:], uint16(len(refBytes)))
	out = append(out, length[:]...)
	out = append(out, refBytes...)
	return out
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) != keystore.KeySize { return nil, fmt.Errorf("%w: KEK must be 32 bytes", ErrKeyUnavailable) }
	block, err := aes.NewCipher(key)
	if err != nil { return nil, fmt.Errorf("initialize AES-256: %w", err) }
	return cipher.NewGCM(block)
}
