package credential

import "context"

type EncryptedStore struct {
	storage              Store
	encryptor            Encryptor
	credentialEncryptor  CredentialBoundEncryptor
}

func NewEncryptedStore(
	storage Store,
	encryptor Encryptor,
) *EncryptedStore {
	return &EncryptedStore{
		storage:   storage,
		encryptor: encryptor,
	}
}

// NewEnvelopeEncryptedStore creates an encrypted store that authenticates each
// record against its credential reference using the versioned envelope codec.
func NewEnvelopeEncryptedStore(
	storage Store,
	encryptor CredentialBoundEncryptor,
) *EncryptedStore {
	return &EncryptedStore{
		storage:             storage,
		credentialEncryptor: encryptor,
	}
}

func (s *EncryptedStore) Get(
	ctx context.Context,
	ref string,
) (Credential, error) {
	stored, err := s.storage.Get(ctx, ref)
	if err != nil {
		return Credential{}, err
	}

	var plaintext []byte
	if s.credentialEncryptor != nil {
		plaintext, err = s.credentialEncryptor.DecryptCredential(ctx, stored.Ref, stored.Value)
	} else {
		plaintext, err = s.encryptor.Decrypt(ctx, stored.Value)
	}
	if err != nil {
		return Credential{}, err
	}

	return Credential{
		Ref:   stored.Ref,
		Value: plaintext,
	}, nil
}

func (s *EncryptedStore) Set(
	ctx context.Context,
	credential Credential,
) error {
	var ciphertext []byte
	var err error
	if s.credentialEncryptor != nil {
		ciphertext, err = s.credentialEncryptor.EncryptCredential(ctx, credential.Ref, credential.Value)
	} else {
		ciphertext, err = s.encryptor.Encrypt(ctx, credential.Value)
	}
	if err != nil {
		return err
	}

	return s.storage.Set(ctx, Credential{
		Ref:   credential.Ref,
		Value: ciphertext,
	})
}

func (s *EncryptedStore) Delete(
	ctx context.Context,
	ref string,
) error {
	return s.storage.Delete(ctx, ref)
}
