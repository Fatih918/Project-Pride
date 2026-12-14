package credential

import (
	"context"
	"errors"
)

var (
	ErrNotFound     = errors.New("credential not found")
	ErrInUse        = errors.New("credential is referenced by one or more AI configurations")
	ErrAlreadyExists = errors.New("credential already exists")
)

type Credential struct {
	Ref   string
	Value []byte
}

type Store interface {
	Get(ctx context.Context, ref string) (Credential, error)
	Set(ctx context.Context, credential Credential) error
	Delete(ctx context.Context, ref string) error
}

// CreateOnlyStore atomically inserts a credential without replacing an
// existing value. Provisioning must use this contract to prevent a retry or
// reference collision from overwriting an unrelated payload.
type CreateOnlyStore interface {
	SetIfAbsent(ctx context.Context, credential Credential) error
}
