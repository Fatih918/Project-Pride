package credentiallifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"time"

	"pride-host/credentialledger"
)

// ExecuteProvisioningWrap validates and claims a single provisioning wrap
// operation while holding the coordinator lock through the cryptographic
// callback. This prevents activation, revocation, or recovery from racing the
// pending-state check and KEK operation.
func (c *Coordinator) ExecuteProvisioningWrap(
	ctx context.Context,
	installationID string,
	workloadID string,
	purpose uint32,
	credentialRef string,
	handle string,
	operationID string,
	fingerprint [32]byte,
	execute func() error,
) error {
	if err := ctx.Err(); err != nil { return err }
	key := credentialledger.Key{InstallationID: installationID, WorkloadID: workloadID, Purpose: purpose, CredentialRef: credentialRef}
	if c == nil || !credentialledgerKeyValid(key) || handle == "" || !validProvisioningOperationID(operationID) ||
		fingerprint == ([32]byte{}) || execute == nil {
		return ErrInvalidRequest
	}
	raw, err := base64.RawURLEncoding.DecodeString(handle)
	if err != nil || len(raw) != 32 { return credentialledger.ErrInvalidProvisioningAttempt }
	hash := sha256.Sum256(raw)

	c.mu.Lock()
	defer c.mu.Unlock()
	record, err := c.ledger.Get(ctx, key)
	if err != nil { return err }
	if record.State != credentialledger.StatePending { return credentialledger.ErrInvalidProvisioningAttempt }
	if err := c.provisioningStore.ClaimProvisioningWrap(ctx, key, hash, time.Now().UTC(), operationID, fingerprint); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil { return err }
	return execute()
}

func validProvisioningOperationID(value string) bool {
	if len(value) < 1 || len(value) > 128 { return false }
	for _, r := range value {
		if r < 0x21 || r > 0x7e { return false }
	}
	return true
}
