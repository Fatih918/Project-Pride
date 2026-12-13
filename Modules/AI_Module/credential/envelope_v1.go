package credential

import (
	"bytes"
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
)

const (
	credentialEnvelopeV1Version   byte = 0x01
	credentialEnvelopeV1SuiteAESGCM byte = 0x01
	credentialEnvelopeV1HeaderSize      = 42
	credentialEnvelopeV1NonceSize       = 12
	credentialEnvelopeV1DEKSize         = 32
	credentialEnvelopeV1WrappedDEKSize  = 48
	credentialEnvelopeV1TagSize         = 16
	credentialEnvelopeV1MaxSize         = 1 << 20
)

var (
	credentialEnvelopeV1Magic = []byte("PRIDECRD")
	ErrInvalidCredentialEnvelope = errors.New("invalid credential envelope")
	ErrUnsupportedCredentialEnvelope = errors.New("unsupported credential envelope")
	ErrCredentialKeyUnavailable = errors.New("credential encryption key unavailable")
	ErrCredentialKeyAuthentication = errors.New("credential DEK wrapping authentication failed")
)

var _ = bytes.Equal

// WrappedCredentialDEK is the Host-produced envelope for one transient DEK.
// The key ID is a non-secret selector; nonce and ciphertext are persisted.
type WrappedCredentialDEK struct {
	KeyID      string
	Nonce      []byte
	Ciphertext []byte
}

// EnvelopeKeyProvider delegates KEK custody and all wrapping operations to the
// Host. Raw KEK material MUST NOT cross this interface or the process boundary.
type EnvelopeKeyProvider interface {
	WrapDEK(ctx context.Context, credentialRef string, dek []byte) (WrappedCredentialDEK, error)
	UnwrapDEK(ctx context.Context, credentialRef, keyID string, nonce, wrapped []byte) ([]byte, error)
}

// CredentialBoundEncryptor binds encryption and authentication to a credential
// reference. It is intentionally separate from the legacy Encryptor contract.
type CredentialBoundEncryptor interface {
	EncryptCredential(ctx context.Context, credentialRef string, plaintext []byte) ([]byte, error)
	DecryptCredential(ctx context.Context, credentialRef string, envelope []byte) ([]byte, error)
}

// CredentialEnvelopeV1 is the parsed, non-secret envelope representation.
// Ciphertext and wrapped DEK remain authenticated encrypted bytes.
type CredentialEnvelopeV1 struct {
	KeyID                 string
	PayloadNonce          []byte
	WrappedDEKNonce       []byte
	WrappedDEK            []byte
	PayloadCiphertext     []byte
}

// EnvelopeV1Encryptor implements the normative PRIDE credential envelope v1.
// It is not wired into the production executable until Host key provisioning
// and the explicit migration path are available.
type EnvelopeV1Encryptor struct {
	keys   EnvelopeKeyProvider
	random io.Reader
}

func NewEnvelopeV1Encryptor(keys EnvelopeKeyProvider) (*EnvelopeV1Encryptor, error) {
	if keys == nil {
		return nil, errors.New("credential envelope key provider must not be nil")
	}
	return &EnvelopeV1Encryptor{keys: keys, random: rand.Reader}, nil
}

func newEnvelopeV1EncryptorWithRandom(keys EnvelopeKeyProvider, random io.Reader) (*EnvelopeV1Encryptor, error) {
	if keys == nil {
		return nil, errors.New("credential envelope key provider must not be nil")
	}
	if random == nil {
		return nil, errors.New("credential envelope random source must not be nil")
	}
	return &EnvelopeV1Encryptor{keys: keys, random: random}, nil
}

func (e *EnvelopeV1Encryptor) EncryptCredential(ctx context.Context, credentialRef string, plaintext []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateCredentialRef(credentialRef); err != nil {
		return nil, err
	}
	if len(plaintext)+credentialEnvelopeV1HeaderSize+1+credentialEnvelopeV1WrappedDEKSize+credentialEnvelopeV1TagSize > credentialEnvelopeV1MaxSize {
		return nil, fmt.Errorf("%w: plaintext exceeds maximum envelope size", ErrInvalidCredentialEnvelope)
	}

	dek := make([]byte, credentialEnvelopeV1DEKSize)
	defer clear(dek)
	if _, err := io.ReadFull(e.random, dek); err != nil {
		return nil, fmt.Errorf("generate credential DEK: %w", err)
	}

	payloadNonce := make([]byte, credentialEnvelopeV1NonceSize)
	if _, err := io.ReadFull(e.random, payloadNonce); err != nil {
		return nil, fmt.Errorf("generate payload nonce: %w", err)
	}

	wrapped, err := e.keys.WrapDEK(ctx, credentialRef, dek)
	if err != nil {
		return nil, fmt.Errorf("%w: wrap credential DEK: %v", ErrCredentialKeyUnavailable, err)
	}
	if err := validateKeyID(wrapped.KeyID); err != nil {
		return nil, err
	}
	if len(wrapped.Nonce) != credentialEnvelopeV1NonceSize ||
		len(wrapped.Ciphertext) != credentialEnvelopeV1WrappedDEKSize {
		return nil, fmt.Errorf(
			"%w: Host returned invalid wrapped DEK fields",
			ErrInvalidCredentialEnvelope,
		)
	}

	version := credentialEnvelopeV1Version
	suite := credentialEnvelopeV1SuiteAESGCM
	payloadAAD := credentialEnvelopeV1AAD("PRIDE-CREDENTIAL-PAYLOAD", version, suite, wrapped.KeyID, credentialRef)
	payloadAEAD, err := newAES256GCM(dek)
	if err != nil {
		return nil, err
	}
	payloadCiphertext := payloadAEAD.Seal(nil, payloadNonce, plaintext, payloadAAD)

	return marshalCredentialEnvelopeV1(CredentialEnvelopeV1{
		KeyID: wrapped.KeyID, PayloadNonce: payloadNonce, WrappedDEKNonce: wrapped.Nonce,
		WrappedDEK: wrapped.Ciphertext, PayloadCiphertext: payloadCiphertext,
	})
}

func (e *EnvelopeV1Encryptor) DecryptCredential(ctx context.Context, credentialRef string, envelope []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateCredentialRef(credentialRef); err != nil {
		return nil, err
	}
	parsed, err := ParseCredentialEnvelopeV1(envelope)
	if err != nil {
		return nil, err
	}
	dek, err := e.keys.UnwrapDEK(
		ctx,
		credentialRef,
		parsed.KeyID,
		parsed.WrappedDEKNonce,
		parsed.WrappedDEK,
	)
	if err != nil {
		if errors.Is(err, ErrCredentialKeyAuthentication) {
			return nil, fmt.Errorf("%w: wrapped DEK authentication failed", ErrInvalidCredentialEnvelope)
		}
		return nil, fmt.Errorf("%w: unwrap credential DEK: %v", ErrCredentialKeyUnavailable, err)
	}
	defer clear(dek)
	if len(dek) != credentialEnvelopeV1DEKSize {
		return nil, fmt.Errorf("%w: Host returned invalid unwrapped DEK length", ErrInvalidCredentialEnvelope)
	}

	version := credentialEnvelopeV1Version
	suite := credentialEnvelopeV1SuiteAESGCM
	payloadAAD := credentialEnvelopeV1AAD("PRIDE-CREDENTIAL-PAYLOAD", version, suite, parsed.KeyID, credentialRef)
	payloadAEAD, err := newAES256GCM(dek)
	if err != nil {
		return nil, err
	}
	plaintext, err := payloadAEAD.Open(nil, parsed.PayloadNonce, parsed.PayloadCiphertext, payloadAAD)
	if err != nil {
		return nil, fmt.Errorf("%w: payload authentication failed", ErrInvalidCredentialEnvelope)
	}
	return plaintext, nil
}

func ParseCredentialEnvelopeV1(data []byte) (CredentialEnvelopeV1, error) {
	if len(data) < credentialEnvelopeV1HeaderSize+1+credentialEnvelopeV1WrappedDEKSize+credentialEnvelopeV1TagSize || len(data) > credentialEnvelopeV1MaxSize {
		return CredentialEnvelopeV1{}, fmt.Errorf("%w: envelope size out of range", ErrInvalidCredentialEnvelope)
	}
	if !bytes.Equal(data[:8], credentialEnvelopeV1Magic) {
		return CredentialEnvelopeV1{}, fmt.Errorf("%w: invalid magic", ErrInvalidCredentialEnvelope)
	}
	if data[8] != credentialEnvelopeV1Version {
		return CredentialEnvelopeV1{}, fmt.Errorf("%w: format version %d", ErrUnsupportedCredentialEnvelope, data[8])
	}
	if data[9] != credentialEnvelopeV1SuiteAESGCM {
		return CredentialEnvelopeV1{}, fmt.Errorf("%w: cipher suite %d", ErrUnsupportedCredentialEnvelope, data[9])
	}
	keyIDLen := int(binary.BigEndian.Uint16(data[10:12]))
	wrappedLen := int(binary.BigEndian.Uint16(data[36:38]))
	payloadLen := uint64(binary.BigEndian.Uint32(data[38:42]))
	if keyIDLen < 1 || keyIDLen > 255 || wrappedLen != credentialEnvelopeV1WrappedDEKSize || payloadLen < credentialEnvelopeV1TagSize {
		return CredentialEnvelopeV1{}, fmt.Errorf("%w: invalid field length", ErrInvalidCredentialEnvelope)
	}
	total := uint64(credentialEnvelopeV1HeaderSize) + uint64(keyIDLen) + uint64(wrappedLen) + payloadLen
	if total != uint64(len(data)) || total > credentialEnvelopeV1MaxSize {
		return CredentialEnvelopeV1{}, fmt.Errorf("%w: inconsistent or trailing data", ErrInvalidCredentialEnvelope)
	}
	offset := credentialEnvelopeV1HeaderSize
	keyID := string(data[offset : offset+keyIDLen])
	if err := validateKeyID(keyID); err != nil {
		return CredentialEnvelopeV1{}, err
	}
	offset += keyIDLen
	wrapped := append([]byte(nil), data[offset:offset+wrappedLen]...)
	offset += wrappedLen
	return CredentialEnvelopeV1{
		KeyID: keyID,
		PayloadNonce: append([]byte(nil), data[12:24]...),
		WrappedDEKNonce: append([]byte(nil), data[24:36]...),
		WrappedDEK: wrapped,
		PayloadCiphertext: append([]byte(nil), data[offset:]...),
	}, nil
}

func marshalCredentialEnvelopeV1(envelope CredentialEnvelopeV1) ([]byte, error) {
	if err := validateKeyID(envelope.KeyID); err != nil {
		return nil, err
	}
	if len(envelope.PayloadNonce) != credentialEnvelopeV1NonceSize ||
		len(envelope.WrappedDEKNonce) != credentialEnvelopeV1NonceSize ||
		len(envelope.WrappedDEK) != credentialEnvelopeV1WrappedDEKSize ||
		len(envelope.PayloadCiphertext) < credentialEnvelopeV1TagSize {
		return nil, fmt.Errorf("%w: invalid field size", ErrInvalidCredentialEnvelope)
	}
	total := credentialEnvelopeV1HeaderSize + len(envelope.KeyID) + len(envelope.WrappedDEK) + len(envelope.PayloadCiphertext)
	if total > credentialEnvelopeV1MaxSize {
		return nil, fmt.Errorf("%w: envelope exceeds maximum size", ErrInvalidCredentialEnvelope)
	}
	result := make([]byte, total)
	copy(result[:8], credentialEnvelopeV1Magic)
	result[8] = credentialEnvelopeV1Version
	result[9] = credentialEnvelopeV1SuiteAESGCM
	binary.BigEndian.PutUint16(result[10:12], uint16(len(envelope.KeyID)))
	copy(result[12:24], envelope.PayloadNonce)
	copy(result[24:36], envelope.WrappedDEKNonce)
	binary.BigEndian.PutUint16(result[36:38], uint16(len(envelope.WrappedDEK)))
	binary.BigEndian.PutUint32(result[38:42], uint32(len(envelope.PayloadCiphertext)))
	offset := credentialEnvelopeV1HeaderSize
	copy(result[offset:], envelope.KeyID)
	offset += len(envelope.KeyID)
	copy(result[offset:], envelope.WrappedDEK)
	offset += len(envelope.WrappedDEK)
	copy(result[offset:], envelope.PayloadCiphertext)
	return result, nil
}

func credentialEnvelopeV1AAD(domain string, version, suite byte, keyID, credentialRef string) []byte {
	keyIDBytes := []byte(keyID)
	refBytes := []byte(credentialRef)
	result := make([]byte, 0, len(domain)+1+1+1+2+len(keyIDBytes)+2+len(refBytes))
	result = append(result, domain...)
	result = append(result, 0, version, suite)
	var length [2]byte
	binary.BigEndian.PutUint16(length[:], uint16(len(keyIDBytes)))
	result = append(result, length[:]...)
	result = append(result, keyIDBytes...)
	binary.BigEndian.PutUint16(length[:], uint16(len(refBytes)))
	result = append(result, length[:]...)
	result = append(result, refBytes...)
	return result
}

func validateCredentialRef(ref string) error {
	if ref == "" || !utf8.ValidString(ref) || len([]byte(ref)) > 65535 {
		return fmt.Errorf("%w: credential reference must be non-empty UTF-8 of at most 65535 bytes", ErrInvalidCredentialEnvelope)
	}
	return nil
}

func validateKeyID(id string) error {
	if len(id) < 1 || len(id) > 255 {
		return fmt.Errorf("%w: key ID length must be 1–255 ASCII bytes", ErrInvalidCredentialEnvelope)
	}
	for _, r := range id {
		if !(r >= 'A' && r <= 'Z') && !(r >= 'a' && r <= 'z') &&
			!(r >= '0' && r <= '9') && !strings.ContainsRune("._-", r) {
			return fmt.Errorf("%w: key ID contains an invalid character", ErrInvalidCredentialEnvelope)
		}
	}
	return nil
}

func newAES256GCM(key []byte) (cipher.AEAD, error) {
	if len(key) != credentialEnvelopeV1DEKSize {
		return nil, fmt.Errorf("%w: AES-256 key must be exactly 32 bytes", ErrInvalidCredentialEnvelope)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create AES-256 cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create AES-GCM: %w", err)
	}
	return aead, nil
}
