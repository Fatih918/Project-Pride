package credential

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestSQLiteStoreSetIfAbsentIsAtomicAndPreservesExistingValue(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(ctx, "file:"+filepath.Join(t.TempDir(), "credentials.db"))
	if err != nil { t.Fatal(err) }
	defer store.Close()

	if err := store.SetIfAbsent(ctx, Credential{Ref: "cred_atomic", Value: []byte("first")}); err != nil { t.Fatal(err) }
	if err := store.SetIfAbsent(ctx, Credential{Ref: "cred_atomic", Value: []byte("second")}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("second insert error = %v, want ErrAlreadyExists", err)
	}
	got, err := store.Get(ctx, "cred_atomic")
	if err != nil { t.Fatal(err) }
	if string(got.Value) != "first" { t.Fatalf("stored value = %q, want first", got.Value) }
}
