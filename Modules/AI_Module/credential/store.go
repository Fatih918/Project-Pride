package credential

import (
	"context"
	"errors"
)

var (
	ErrNotFound = errors.New("credential not found")
	ErrInUse    = errors.New("credential is referenced by one or more AI configurations")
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
