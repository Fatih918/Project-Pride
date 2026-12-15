package credentialledger

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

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


func TestSQLiteLedgerPersistsAndValidatesProvisioningAttempt(t *testing.T) {
	ctx := context.Background()
	store, path := openTestStore(t)
	hash := sha256.Sum256([]byte("one-time-handle"))
	expires := time.Now().UTC().Add(time.Minute)
	if _, err := store.CreatePendingWithAttempt(ctx, testKey(), hash, expires); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetProvisioningAttempt(ctx, testKey(), sha256.Sum256([]byte("wrong-handle")), time.Now()); !errors.Is(err, ErrProvisioningAttemptNotFound) {
		t.Fatalf("wrong handle error=%v, want not found", err)
	}
	attempt, err := store.GetProvisioningAttempt(ctx, testKey(), hash, time.Now())
	if err != nil { t.Fatal(err) }
	if attempt.State != ProvisioningAttemptActive || !attempt.ExpiresAt.Equal(expires.Truncate(time.Nanosecond)) {
		t.Fatalf("unexpected provisioning attempt: %+v", attempt)
	}
	if err := store.Close(); err != nil { t.Fatal(err) }
	reopened, err := OpenSQLite(path)
	if err != nil { t.Fatal(err) }
	defer reopened.Close()
	if _, err := reopened.GetProvisioningAttempt(ctx, testKey(), hash, time.Now()); err != nil {
		t.Fatalf("attempt did not survive reopen: %v", err)
	}
}

func TestSQLiteLedgerProvisioningAttemptExpiryAndInvalidation(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	defer store.Close()
	hash := sha256.Sum256([]byte("expiring-handle"))
	expires := time.Now().UTC().Add(time.Minute)
	if _, err := store.CreatePendingWithAttempt(ctx, testKey(), hash, expires); err != nil { t.Fatal(err) }
	if _, err := store.GetProvisioningAttempt(ctx, testKey(), hash, expires); !errors.Is(err, ErrProvisioningAttemptExpired) {
		t.Fatalf("expired handle error=%v, want expired", err)
	}
	if err := store.InvalidateProvisioningAttempt(ctx, testKey()); err != nil { t.Fatal(err) }
	if err := store.InvalidateProvisioningAttempt(ctx, testKey()); err != nil { t.Fatalf("invalidation not idempotent: %v", err) }
	if _, err := store.GetProvisioningAttempt(ctx, testKey(), hash, time.Now()); !errors.Is(err, ErrProvisioningAttemptInvalidated) {
		t.Fatalf("invalidated handle error=%v, want invalidated", err)
	}
}

func TestSQLiteLedgerListsAbandonedPendingRecords(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	defer store.Close()
	key := testKey()
	hash := sha256.Sum256([]byte("expired-handle"))
	if _, err := store.CreatePendingWithAttempt(ctx, key, hash, time.Now().UTC().Add(10*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	keys, err := store.ListAbandonedProvisioningRecords(ctx, time.Now().UTC())
	if err != nil { t.Fatal(err) }
	if len(keys) != 1 || keys[0] != key { t.Fatalf("expired keys=%+v, want %+v", keys, key) }
}


func TestSQLiteLedgerMigratesVersionOneToProvisioningAttempts(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { t.Fatal(err) }
	path := filepath.Join(dir, "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil { t.Fatal(err) }
	_, err = db.Exec(`
CREATE TABLE credential_ownership (
    installation_id TEXT NOT NULL,
    workload_id TEXT NOT NULL,
    purpose INTEGER NOT NULL,
    credential_ref TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('pending', 'active', 'revoking', 'revoked')),
    revision INTEGER NOT NULL CHECK (revision >= 1),
    created_at_ns INTEGER NOT NULL,
    updated_at_ns INTEGER NOT NULL,
    PRIMARY KEY (installation_id, workload_id, purpose, credential_ref)
);
CREATE INDEX credential_ownership_state_idx ON credential_ownership(state, updated_at_ns);
PRAGMA user_version = 1;
`)
	if err != nil { t.Fatal(err) }
	if err := db.Close(); err != nil { t.Fatal(err) }
	if err := os.Chmod(path, 0o600); err != nil { t.Fatal(err) }

	store, err := OpenSQLite(path)
	if err != nil { t.Fatalf("migrate v1 ledger: %v", err) }
	defer store.Close()
	var version int
	if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil { t.Fatal(err) }
	if version != 4 { t.Fatalf("schema version=%d, want 4", version) }
	var tableCount int
	if err := store.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='credential_provisioning_attempts'").Scan(&tableCount); err != nil { t.Fatal(err) }
	if tableCount != 1 { t.Fatal("provisioning attempt table missing after migration") }
	var claimTableCount int
	if err := store.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='credential_provisioning_wrap_claims'").Scan(&claimTableCount); err != nil { t.Fatal(err) }
	if claimTableCount != 1 { t.Fatal("provisioning wrap claim table missing after migration") }
}


func TestSQLiteLedgerListsPendingRecordWithoutAttemptAsAbandoned(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	defer store.Close()
	key := testKey()
	if _, err := store.CreatePending(ctx, key); err != nil { t.Fatal(err) }
	keys, err := store.ListAbandonedProvisioningRecords(ctx, time.Now().UTC())
	if err != nil { t.Fatal(err) }
	if len(keys) != 1 || keys[0] != key {
		t.Fatalf("abandoned pending keys=%+v, want %+v", keys, key)
	}
}


func TestSQLiteLedgerRollsBackOwnershipWhenHandleHashCollides(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	defer store.Close()
	firstKey := testKey()
	hash := sha256.Sum256([]byte("globally-unique-handle"))
	if _, err := store.CreatePendingWithAttempt(ctx, firstKey, hash, time.Now().UTC().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	secondKey := firstKey
	secondKey.CredentialRef = "cred_test_456"
	if _, err := store.CreatePendingWithAttempt(ctx, secondKey, hash, time.Now().UTC().Add(time.Minute)); err == nil {
		t.Fatal("duplicate handle hash was accepted")
	}
	if _, err := store.Get(ctx, secondKey); !errors.Is(err, ErrNotFound) {
		t.Fatalf("failed reservation left an ownership row behind: %v", err)
	}
}


func TestSQLiteProvisioningIdempotencyReusesReferenceAndRotatesHandle(t *testing.T) {
	ctx:=context.Background()
	store,path:=openTestStore(t)
	base:=testKey()
	requestHash:=sha256.Sum256([]byte("stable-request-id"))
	fingerprint:=sha256.Sum256([]byte("purpose=1;ttl_seconds=60"))
	firstHandle:=sha256.Sum256([]byte("first-handle"))
	secondHandle:=sha256.Sum256([]byte("second-handle"))
	firstKey:=base
	firstKey.CredentialRef="cred_idempotent_first"
	expiry:=time.Now().UTC().Add(time.Minute)
	first,firstExpiry,issued,err:=store.CreatePendingWithAttemptIdempotency(ctx,firstKey,requestHash,fingerprint,firstHandle,expiry)
	if err!=nil{t.Fatal(err)}
	if !issued || first.Key.CredentialRef!=firstKey.CredentialRef{t.Fatalf("first reservation = %+v issued=%v",first,issued)}
	if err:=store.Close();err!=nil{t.Fatal(err)}
	store,err=OpenSQLite(path);if err!=nil{t.Fatal(err)}
	defer store.Close()
	secondKey:=base
	secondKey.CredentialRef="cred_idempotent_second"
	second,secondExpiry,issued,err:=store.CreatePendingWithAttemptIdempotency(ctx,secondKey,requestHash,fingerprint,secondHandle,time.Now().Add(time.Minute))
	if err!=nil{t.Fatal(err)}
	if !issued || second.Key.CredentialRef!=first.Key.CredentialRef{t.Fatalf("retry did not reuse original reference: %+v",second)}
	if !secondExpiry.Equal(firstExpiry){t.Fatalf("retry extended expiry: %v != %v",secondExpiry,firstExpiry)}
	if _,err:=store.GetProvisioningAttempt(ctx,second.Key,secondHandle,time.Now());err!=nil{t.Fatalf("latest handle not accepted: %v",err)}
	if _,err:=store.GetProvisioningAttempt(ctx,first.Key,firstHandle,time.Now());!errors.Is(err,ErrProvisioningAttemptNotFound){t.Fatalf("superseded handle accepted: %v",err)}
}

func TestSQLiteProvisioningIdempotencyRejectsChangedRequestAndPreservesCompletedState(t *testing.T) {
	ctx:=context.Background()
	store,_:=openTestStore(t)
	defer store.Close()
	key:=testKey()
	requestHash:=sha256.Sum256([]byte("stable-request-id"))
	fingerprint:=sha256.Sum256([]byte("purpose=1;ttl_seconds=60"))
	handle:=sha256.Sum256([]byte("handle"))
	if _,_,_,err:=store.CreatePendingWithAttemptIdempotency(ctx,key,requestHash,fingerprint,handle,time.Now().Add(time.Minute));err!=nil{t.Fatal(err)}
	changed:=sha256.Sum256([]byte("purpose=1;ttl_seconds=120"))
	if _,_,_,err:=store.CreatePendingWithAttemptIdempotency(ctx,key,requestHash,changed,sha256.Sum256([]byte("new-handle")),time.Now().Add(time.Minute));!errors.Is(err,ErrProvisioningIdempotencyConflict){t.Fatalf("changed request error=%v",err)}
	record,err:=store.Get(ctx,key);if err!=nil{t.Fatal(err)}
	record,err=store.Transition(ctx,key,StatePending,record.Revision,StateRevoking);if err!=nil{t.Fatal(err)}
	record,err=store.Transition(ctx,key,StateRevoking,record.Revision,StateRevoked);if err!=nil{t.Fatal(err)}
	got,_,issued,err:=store.CreatePendingWithAttemptIdempotency(ctx,key,requestHash,fingerprint,sha256.Sum256([]byte("third-handle")),time.Now().Add(time.Minute))
	if err!=nil{t.Fatal(err)}
	if issued || got.State!=StateRevoked{t.Fatalf("completed idempotency key was reissued: state=%s issued=%v",got.State,issued)}
}
