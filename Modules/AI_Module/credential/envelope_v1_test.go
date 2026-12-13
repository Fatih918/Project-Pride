package credential

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"testing"
)

type envelopeTestKeyring struct {
	active KeyEncryptionKey
	keys   map[string][]byte
}

func (k envelopeTestKeyring) ActiveKEK(context.Context) (KeyEncryptionKey, error) {
	return KeyEncryptionKey{ID: k.active.ID, Material: append([]byte(nil), k.active.Material...)}, nil
}

func (k envelopeTestKeyring) KEK(_ context.Context, id string) ([]byte, error) {
	key, ok := k.keys[id]
	if !ok {
		return nil, ErrCredentialKeyUnavailable
	}
	return append([]byte(nil), key...), nil
}

func testEnvelopeKeyring() envelopeTestKeyring {
	kek := decodeHex(tHexKek)
	return envelopeTestKeyring{
		active: KeyEncryptionKey{ID: "test-kek-01", Material: kek},
		keys: map[string][]byte{
			"test-kek-01": kek,
			// Same material under another ID lets the test prove that key ID
			// itself is authenticated, not merely used as a lookup selector.
			"test-kek-02": kek,
		},
	}
}

const (
	tHexKek = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	tHexDek = "202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f"
)

func decodeHex(value string) []byte {
	result := make([]byte, len(value)/2)
	for i := range result {
		var b byte
		for _, c := range value[i*2 : i*2+2] {
			b <<= 4
			switch {
			case c >= '0' && c <= '9':
				b |= byte(c - '0')
			case c >= 'a' && c <= 'f':
				b |= byte(c-'a') + 10
			case c >= 'A' && c <= 'F':
				b |= byte(c-'A') + 10
			}
		}
		result[i] = b
	}
	return result
}

func TestEnvelopeV1DeterministicVector(t *testing.T) {
	random := append(decodeHex(tHexDek),
		decodeHex("000102030405060708090a0b")...)
	random = append(random, decodeHex("0c0d0e0f1011121314151617")...)
	encryptor, err := newEnvelopeV1EncryptorWithRandom(testEnvelopeKeyring(), bytes.NewReader(random))
	if err != nil {
		t.Fatal(err)
	}

	got, err := encryptor.EncryptCredential(context.Background(), "cred_test_001", []byte("vector-secret"))
	if err != nil {
		t.Fatalf("EncryptCredential() error = %v", err)
	}
	const expected = "UFJJREVDUkQBAQALAAECAwQFBgcICQoLDA0ODxAREhMUFRYXADAAAAAddGVzdC1rZWstMDG430v7W1PadB8DYv69pgjIZTLf3cJIDZ2jm8Db2J3+xfUw+VoneCP/kZWSTWqnLBMqNz7TJUfGn9mau6NShpyghQjOryx5OTW3WXpw/Q=="
	if encoded := base64.StdEncoding.EncodeToString(got); encoded != expected {
		t.Fatalf("envelope vector mismatch:\n got %s\nwant %s", encoded, expected)
	}
	if len(got) != 130 {
		t.Fatalf("envelope length = %d, want 130", len(got))
	}

	parsed, err := ParseCredentialEnvelopeV1(got)
	if err != nil {
		t.Fatalf("ParseCredentialEnvelopeV1() error = %v", err)
	}
	if parsed.KeyID != "test-kek-01" {
		t.Fatalf("key ID = %q, want test-kek-01", parsed.KeyID)
	}
	plaintext, err := encryptor.DecryptCredential(context.Background(), "cred_test_001", got)
	if err != nil {
		t.Fatalf("DecryptCredential() error = %v", err)
	}
	if string(plaintext) != "vector-secret" {
		t.Fatalf("plaintext = %q, want vector-secret", plaintext)
	}
}

func TestEnvelopeV1BindsCredentialReferenceAndKeyID(t *testing.T) {
	random := bytes.NewReader(bytes.Repeat([]byte{0x42}, 32+12+12))
	encryptor, err := newEnvelopeV1EncryptorWithRandom(testEnvelopeKeyring(), random)
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := encryptor.EncryptCredential(context.Background(), "cred-a", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := encryptor.DecryptCredential(context.Background(), "cred-b", envelope); !errors.Is(err, ErrInvalidCredentialEnvelope) {
		t.Fatalf("wrong credential ref error = %v, want ErrInvalidCredentialEnvelope", err)
	}

	changedID := append([]byte(nil), envelope...)
	copy(changedID[42:53], "test-kek-02")
	if _, err := encryptor.DecryptCredential(context.Background(), "cred-a", changedID); !errors.Is(err, ErrInvalidCredentialEnvelope) {
		t.Fatalf("changed key ID error = %v, want authentication failure", err)
	}
}

func TestParseCredentialEnvelopeV1RejectsMalformedInput(t *testing.T) {
	random := bytes.NewReader(bytes.Repeat([]byte{0x24}, 56))
	encryptor, err := newEnvelopeV1EncryptorWithRandom(testEnvelopeKeyring(), random)
	if err != nil {
		t.Fatal(err)
	}
	valid, err := encryptor.EncryptCredential(context.Background(), "cred-a", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}

	tests := map[string][]byte{
		"truncated": valid[:len(valid)-1],
		"trailing": append(append([]byte(nil), valid...), 0),
		"bad magic": append([]byte("NOTACRED"), valid[8:]...),
		"bad key length": func() []byte { b := append([]byte(nil), valid...); b[11] = 0; return b }(),
		"bad wrapped length": func() []byte { b := append([]byte(nil), valid...); b[37] = 47; return b }(),
		"bad payload length": func() []byte { b := append([]byte(nil), valid...); b[41]--; return b }(),
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseCredentialEnvelopeV1(input); !errors.Is(err, ErrInvalidCredentialEnvelope) {
				t.Fatalf("ParseCredentialEnvelopeV1() error = %v, want ErrInvalidCredentialEnvelope", err)
			}
		})
	}
}

func TestEnvelopeV1RejectsUnsupportedVersionAndSuite(t *testing.T) {
	random := bytes.NewReader(bytes.Repeat([]byte{0x17}, 56))
	encryptor, err := newEnvelopeV1EncryptorWithRandom(testEnvelopeKeyring(), random)
	if err != nil {
		t.Fatal(err)
	}
	valid, err := encryptor.EncryptCredential(context.Background(), "cred-a", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	for name, offset := range map[string]int{"version": 8, "suite": 9} {
		t.Run(name, func(t *testing.T) {
			modified := append([]byte(nil), valid...)
			modified[offset] = 0x7f
			if _, err := ParseCredentialEnvelopeV1(modified); !errors.Is(err, ErrUnsupportedCredentialEnvelope) {
				t.Fatalf("error = %v, want ErrUnsupportedCredentialEnvelope", err)
			}
		})
	}
}

func TestEnvelopeV1RejectsMissingKeyAndInvalidInputs(t *testing.T) {
	random := bytes.NewReader(bytes.Repeat([]byte{0x31}, 56))
	encryptor, err := newEnvelopeV1EncryptorWithRandom(testEnvelopeKeyring(), random)
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := encryptor.EncryptCredential(context.Background(), "cred-a", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	missing := envelopeTestKeyring{keys: map[string][]byte{}}
	missingEncryptor, err := NewEnvelopeV1Encryptor(missing)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := missingEncryptor.DecryptCredential(context.Background(), "cred-a", envelope); !errors.Is(err, ErrCredentialKeyUnavailable) {
		t.Fatalf("missing key error = %v, want ErrCredentialKeyUnavailable", err)
	}
	if _, err := encryptor.EncryptCredential(context.Background(), "", []byte("secret")); !errors.Is(err, ErrInvalidCredentialEnvelope) {
		t.Fatalf("empty ref error = %v, want ErrInvalidCredentialEnvelope", err)
	}
}

func TestEnvelopeEncryptedStoreBindsStoredCredentialReference(t *testing.T) {
	random := bytes.NewReader(bytes.Repeat([]byte{0x55}, 56))
	encryptor, err := newEnvelopeV1EncryptorWithRandom(testEnvelopeKeyring(), random)
	if err != nil {
		t.Fatal(err)
	}
	raw := NewMemoryStore()
	store := NewEnvelopeEncryptedStore(raw, encryptor)
	ctx := context.Background()
	want := Credential{Ref: "cred-store-bound", Value: []byte("store-secret")}
	if err := store.Set(ctx, want); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	stored, err := raw.Get(ctx, want.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(stored.Value, want.Value) {
		t.Fatal("raw store contains plaintext credential")
	}
	got, err := store.Get(ctx, want.Ref)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.Ref != want.Ref || !bytes.Equal(got.Value, want.Value) {
		t.Fatalf("Get() = %#v, want ref %q and original secret", got, want.Ref)
	}
}
