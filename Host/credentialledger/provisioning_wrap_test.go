package credentialledger

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"
)

func TestProvisioningWrapClaimIsBoundAndReplaySafe(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	defer store.Close()
	key := testKey()
	handleHash := sha256.Sum256([]byte("provisioning-handle"))
	fingerprint := sha256.Sum256([]byte("request-A"))
	if _, err := store.CreatePendingWithAttempt(ctx, key, handleHash, time.Now().UTC().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := store.ClaimProvisioningWrap(ctx, key, handleHash, now, "operation-1", fingerprint); err != nil {
		t.Fatal(err)
	}
	if err := store.ClaimProvisioningWrap(ctx, key, handleHash, now, "operation-1", fingerprint); err != nil {
		t.Fatalf("identical retry rejected: %v", err)
	}
	if err := store.ClaimProvisioningWrap(ctx, key, handleHash, now, "operation-2", fingerprint); !errors.Is(err, ErrInvalidProvisioningAttempt) {
		t.Fatalf("different operation ID accepted: %v", err)
	}
	otherFingerprint := sha256.Sum256([]byte("request-B"))
	if err := store.ClaimProvisioningWrap(ctx, key, handleHash, now, "operation-1", otherFingerprint); !errors.Is(err, ErrInvalidProvisioningAttempt) {
		t.Fatalf("changed request fingerprint accepted: %v", err)
	}
	if err := store.ClaimProvisioningWrap(ctx, key, sha256.Sum256([]byte("wrong")), now, "operation-1", fingerprint); !errors.Is(err, ErrProvisioningAttemptNotFound) {
		t.Fatalf("wrong handle accepted: %v", err)
	}
}

func TestProvisioningWrapClaimRejectsExpiredAndInvalidatedAttempt(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	defer store.Close()
	key := testKey()
	hash := sha256.Sum256([]byte("handle"))
	fingerprint := sha256.Sum256([]byte("fingerprint"))
	expires := time.Now().UTC().Add(time.Minute)
	if _, err := store.CreatePendingWithAttempt(ctx, key, hash, expires); err != nil { t.Fatal(err) }
	if err := store.ClaimProvisioningWrap(ctx, key, hash, expires, "operation", fingerprint); !errors.Is(err, ErrProvisioningAttemptExpired) {
		t.Fatalf("expired attempt accepted: %v", err)
	}
	if err := store.InvalidateProvisioningAttempt(ctx, key); err != nil { t.Fatal(err) }
	if err := store.ClaimProvisioningWrap(ctx, key, hash, time.Now().UTC(), "operation", fingerprint); !errors.Is(err, ErrProvisioningAttemptInvalidated) {
		t.Fatalf("invalidated attempt accepted: %v", err)
	}
}
