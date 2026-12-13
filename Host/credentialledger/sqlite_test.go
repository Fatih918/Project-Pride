package credentialledger

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"pride-host/credentialkeys"
)

func testKey() Key {
	return Key{
		InstallationID: "installation-test",
		WorkloadID:     "ai-module",
		Purpose:        credentialkeys.PurposeAICredentialStorage,
		CredentialRef:  "cred_test_123",
	}
}

func openTestStore(t *testing.T) (*SQLiteStore, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "ownership.db")
	store, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	return store, path
}

func TestSQLiteLedgerPersistsRecordsAcrossReopen(t *testing.T) {
	ctx := context.Background()
	store, path := openTestStore(t)
	created, err := store.CreatePending(ctx, testKey())
	if err != nil {
		t.Fatal(err)
	}
	if created.State != StatePending || created.Revision != 1 {
		t.Fatalf("unexpected created record: %+v", created)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.Get(ctx, testKey())
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StatePending || got.Revision != 1 || got.Key != testKey() {
		t.Fatalf("record did not survive reopen: %+v", got)
	}
}

func TestSQLiteLedgerEnforcesRevisionedLifecycle(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	defer store.Close()

	record, err := store.CreatePending(ctx, testKey())
	if err != nil {
		t.Fatal(err)
	}
	record, err = store.Transition(ctx, testKey(), StatePending, record.Revision, StateActive)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != StateActive || record.Revision != 2 {
		t.Fatalf("unexpected active record: %+v", record)
	}
	record, err = store.Transition(ctx, testKey(), StateActive, record.Revision, StateRevoking)
	if err != nil {
		t.Fatal(err)
	}
	record, err = store.Transition(ctx, testKey(), StateRevoking, record.Revision, StateRevoked)
	if err != nil {
		t.Fatal(err)
	}
	if record.State != StateRevoked || record.Revision != 4 {
		t.Fatalf("unexpected revoked record: %+v", record)
	}
}

func TestSQLiteLedgerRejectsStaleRevisionAndInvalidTransitions(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	defer store.Close()

	record, err := store.CreatePending(ctx, testKey())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Transition(ctx, testKey(), StatePending, record.Revision+1, StateActive); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected revision conflict, got %v", err)
	}
	if _, err := store.Transition(ctx, testKey(), StatePending, record.Revision, StateRevoked); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("expected invalid transition, got %v", err)
	}
}

func TestSQLiteLedgerRejectsDuplicateOwnershipAndRetainsTombstone(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	defer store.Close()

	record, err := store.CreatePending(ctx, testKey())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreatePending(ctx, testKey()); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected duplicate conflict, got %v", err)
	}
	record, err = store.Transition(ctx, testKey(), StatePending, record.Revision, StateRevoking)
	if err != nil {
		t.Fatal(err)
	}
	record, err = store.Transition(ctx, testKey(), StateRevoking, record.Revision, StateRevoked)
	if err != nil {
		t.Fatal(err)
	}
	records, err := store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].State != StateRevoked {
		t.Fatalf("revoked tombstone missing: %+v", records)
	}
	if _, err := store.CreatePending(ctx, testKey()); !errors.Is(err, ErrConflict) {
		t.Fatalf("revoked reference was reused: %v", err)
	}
}

func TestOpenSQLiteRejectsUnsafeDirectoryAndSymlink(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "unsafe")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenSQLite(filepath.Join(dir, "ledger.db")); err == nil {
		t.Fatal("expected unsafe directory rejection")
	}

	safe := filepath.Join(root, "safe")
	if err := os.Mkdir(safe, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(safe, "target.db")
	if err := os.WriteFile(target, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(safe, "link.db")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenSQLite(link); err == nil {
		t.Fatal("expected symlink rejection")
	}
}
