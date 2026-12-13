// Package keystore owns durable Host KEK storage. It never handles credential
// plaintext or payload DEKs.
package keystore

import (
	"context"
	"errors"
)

const KeySize = 32

var ErrKeyNotFound = errors.New("credential key not found")

// Key contains Host-owned KEK material. Callers must not retain Material longer
// than required and must clear mutable copies after cryptographic use.
type Key struct {
	ID       string
	Material []byte
}

// Store persists KEKs and identifies the active wrapping key. Implementations
// must return independent key-material buffers to callers.
type Store interface {
	Active(ctx context.Context) (Key, error)
	Get(ctx context.Context, id string) (Key, error)
	Rotate(ctx context.Context) (Key, error)
}
