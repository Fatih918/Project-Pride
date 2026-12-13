//go:build linux

package keystore

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func newTestStore(t *testing.T) (*LinuxFileStore, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { t.Fatal(err) }
	store, err := NewLinuxFileStore(dir, os.Getuid())
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = store.Close() })
	return store, dir
}

func TestRotateActiveAndGetRetainsPreviousKey(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()
	first, err := store.Rotate(ctx)
	if err != nil { t.Fatal(err) }
	if first.ID == "" || len(first.Material) != KeySize { t.Fatalf("invalid first key: %#v", first) }
	active, err := store.Active(ctx)
	if err != nil { t.Fatal(err) }
	if active.ID != first.ID || string(active.Material) != string(first.Material) { t.Fatal("active key differs from rotated key") }
	second, err := store.Rotate(ctx)
	if err != nil { t.Fatal(err) }
	if second.ID == first.ID { t.Fatal("rotation reused key ID") }
	previous, err := store.Get(ctx, first.ID)
	if err != nil { t.Fatal(err) }
	if string(previous.Material) != string(first.Material) { t.Fatal("previous key was not retained") }
	current, err := store.Active(ctx)
	if err != nil { t.Fatal(err) }
	if current.ID != second.ID { t.Fatal("new key was not activated") }
	clear(first.Material); clear(second.Material); clear(active.Material); clear(previous.Material); clear(current.Material)
}

func TestRejectsInsecureDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil { t.Fatal(err) }
	if _, err := NewLinuxFileStore(dir, os.Getuid()); err == nil { t.Fatal("expected unsafe directory rejection") }
}

func TestRejectsSymlinkKeyFile(t *testing.T) {
	store, dir := newTestStore(t)
	key, err := store.Rotate(context.Background())
	if err != nil { t.Fatal(err) }
	path := filepath.Join(dir, "key-"+key.ID+".bin")
	if err := os.Remove(path); err != nil { t.Fatal(err) }
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, make([]byte, KeySize), 0o600); err != nil { t.Fatal(err) }
	if err := os.Symlink(target, path); err != nil { t.Fatal(err) }
	if _, err := store.Get(context.Background(), key.ID); err == nil { t.Fatal("expected symlink rejection") }
	clear(key.Material)
}

func TestHonorsCanceledContext(t *testing.T) {
	store, _ := newTestStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.Active(ctx); err == nil { t.Fatal("expected context cancellation") }
	if _, err := store.Rotate(ctx); err == nil { t.Fatal("expected context cancellation") }
}
