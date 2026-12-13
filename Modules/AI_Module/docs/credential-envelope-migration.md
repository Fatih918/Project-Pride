# Credential Envelope v1 migration engine

The credential package exposes `MigrateSQLiteCredentialsToEnvelopeV1` as a low-level migration primitive. It converts legacy AES-GCM ciphertext rows into credential-reference-bound Envelope v1 records.

## Safety properties

- Legacy ciphertext is decrypted only in process memory.
- Plaintext buffers are cleared after encryption and after round-trip verification.
- The target envelope is decrypted again and compared with the original plaintext before any database replacement.
- Each row is replaced with a SQLite compare-and-swap update matching both credential reference and exact original ciphertext.
- A concurrent update is never overwritten; the operation returns `ErrCredentialMigrationConflict`.
- Existing valid Envelope v1 records are validated and skipped.
- Malformed records carrying the Envelope v1 magic are rejected, not misclassified as legacy ciphertext.
- Progress is reported without returning credential values or ciphertext.
- The migration is resumable: if a later record fails, already converted rows remain Envelope v1 and are skipped on the next run.

## Operational preconditions

1. Stop every AI Module process that can write to the credential database.
2. Take a verified, restorable backup of the database.
3. Preserve the legacy AES-256 key through the approved secret-management path.
4. Establish Host authorization for every credential reference under the correct installation and workload principal.
5. Run migration through a trusted operator workflow, then verify all rows and restore normal service.

The compare-and-swap guard prevents stale ciphertext from being replaced, but it does not make online migration safe. The caller must provide an offline maintenance window so rows cannot be inserted behind the migration cursor or changed while the scan is running.

## Current integration boundary

This PR adds the tested migration engine, not an operator command or automatic startup migration. The Host key service's normal Wrap/Unwrap methods require an active Host authorization grant. Legacy AI Module rows are not proof of ownership and must not be granted automatically based only on their opaque credential references.

The trusted Host workflow that adopts existing credential references into the Host ownership ledger and publishes the corresponding grants is a separate prerequisite. Until that exists, do not run the migration engine against production data through the normal HostKeyProvider. Host-backed startup continues to fail closed on legacy records.
