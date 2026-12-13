# AI credential envelope format v1

**Status:** Normative format specification  
**Date:** 2026-12-13  
**Related:** ADR-017 — Host-Owned AI Credential Encryption Key Lifecycle

This document fixes the byte-level representation and authenticated-data rules for the first envelope implementation. It does not claim that the format is implemented or that the current SQLite records have been migrated.

## 1. Cryptographic suite

Version 1 supports exactly one suite:

- Suite ID: `0x01`
- Payload cipher: AES-256-GCM
- DEK wrapping cipher: AES-256-GCM
- DEK length: exactly 32 bytes
- KEK length: exactly 32 bytes
- GCM nonce length: exactly 12 bytes
- GCM authentication tag length: exactly 16 bytes
- Nonces: independently generated using a cryptographically secure random source for each encryption operation.

Unknown suite IDs MUST fail closed. Implementations MUST NOT infer or negotiate another algorithm from ciphertext shape.

## 2. Binary envelope layout

All integers are unsigned big-endian. The envelope is a concatenation of the following fields in exactly this order:

| Field | Size | Requirement |
|---|---:|---|
| Magic | 8 bytes | ASCII `PRIDECRD` |
| Format version | 1 byte | `0x01` |
| Suite ID | 1 byte | `0x01` |
| Key ID length | 2 bytes | 1–255 |
| Payload nonce | 12 bytes | AES-GCM nonce |
| Wrapped-DEK nonce | 12 bytes | AES-GCM nonce |
| Wrapped-DEK length | 2 bytes | MUST equal 48 |
| Payload ciphertext length | 4 bytes | At least 16 |
| Key ID | variable | Exactly Key ID length bytes |
| Wrapped DEK | 48 bytes | 32-byte DEK + 16-byte GCM tag |
| Payload ciphertext | variable | Plaintext length + 16-byte GCM tag |

The fixed header is 42 bytes. The minimum valid envelope is 107 bytes (42-byte header + 1-byte key ID + 48-byte wrapped DEK + 16-byte payload ciphertext).

Key IDs MUST be non-empty ASCII matching `[A-Za-z0-9._-]{1,255}`. They are identifiers, not secrets. Implementations MUST reject invalid encoding, invalid characters, zero lengths, integer overflow, truncated fields, unexpected lengths, and trailing bytes. The declared payload ciphertext length MUST consume the exact remaining bytes after the key ID and wrapped DEK.

The parser MUST validate all lengths before allocating based on attacker-controlled values. It MUST enforce a documented maximum envelope size consistent with the credential-store limit; until a configurable store limit exists, implementations MUST use a conservative fixed maximum of 1 MiB.

## 3. Key hierarchy

For each credential write:

1. Obtain the active `(keyID, KEK)` from the injected key-provider boundary. KEK is exactly 32 bytes.
2. Generate a fresh random 32-byte DEK.
3. Generate independent 12-byte payload and wrapping nonces.
4. Encrypt credential plaintext with the DEK and payload AAD.
5. Encrypt the DEK with the KEK and wrapping AAD.
6. Serialize the envelope according to section 2.
7. Clear temporary DEK and plaintext copies where practical; Go does not guarantee compiler-proof zeroization of all copies.

The same DEK MUST NOT be reused for another credential record or another write. Replacing a credential value generates a new DEK and fresh nonces.

## 4. Associated data (AAD)

The credential reference is required at the encryption boundary. Both AEAD operations MUST authenticate context using the following exact byte sequence.

For payload encryption, the domain string is ASCII `PRIDE-CREDENTIAL-PAYLOAD`. For DEK wrapping, it is ASCII `PRIDE-CREDENTIAL-KEK-WRAP`.

AAD is:

```
domain || 0x00
       || format_version (1 byte)
       || suite_id (1 byte)
       || key_id_length (uint16 big-endian)
       || key_id (ASCII bytes)
       || credential_ref_length (uint16 big-endian)
       || credential_ref (UTF-8 bytes)
```

Credential references MUST be non-empty valid UTF-8 and no longer than 65535 bytes. AAD is not serialized separately; it is reconstructed from the envelope metadata and the credential reference supplied by the caller.

Changing the credential reference, key ID, format version, or suite ID MUST cause AEAD authentication failure. The payload and wrapped-DEK domains MUST remain distinct.

## 5. Parsing and failure behavior

- Unknown magic/version/suite, malformed lengths, invalid key IDs, or trailing bytes are format errors.
- A recognized magic with an unsupported version MUST NOT fall back to legacy decryption.
- A missing KEK for the envelope key ID is a key-availability error, not a signal to try another key.
- A wrong KEK, modified nonce/ciphertext/tag, or mismatched credential reference MUST fail authentication.
- No plaintext or key material may be returned on any failure.
- Error messages may include the credential reference and key ID only if those identifiers are safe for the relevant diagnostic boundary. They MUST NOT include ciphertext, plaintext, DEK, KEK, or raw provider response content.

## 6. Legacy record migration

The legacy format is the current AES-GCM representation: 12-byte nonce followed by AES-GCM ciphertext and tag, with no magic, version, key ID, or AAD. It is not self-describing and relies on the existing environment-supplied 32-byte key.

Migration requirements:

1. Legacy decryption is enabled only when the operator explicitly configures the legacy key source for migration. The new key provider supplies the target active KEK.
2. A record is considered legacy only when it does not begin with the exact 8-byte magic. A record beginning with the magic but containing an invalid or unsupported envelope MUST fail closed and MUST NOT be interpreted as legacy.
3. Decrypt the legacy value using the legacy AES-GCM implementation, then immediately encrypt it into v1 using a fresh DEK, nonces, target KEK, and credential-reference AAD.
4. Replace each row with a compare-and-swap update conditioned on both `ref` and the exact old blob. If the row changed concurrently, discard the candidate envelope and retry from the current value; never overwrite a newer credential.
5. Migration MUST be resumable and idempotent. A restart may encounter a mixture of legacy and v1 rows.
6. Keep the legacy key available until a complete scan proves no legacy rows remain and a verified backup/recovery point exists.
7. Do not delete or overwrite a legacy value unless the replacement envelope has been durably committed and can be read back and authenticated.
8. Migration failures MUST identify the affected record reference without logging its secret or ciphertext. The service must remain fail-closed for that record.

This specification does not define automatic migration at startup. A separate authorized migration command/service and operational runbook are required.

## 7. Deterministic test vector

The following vector fixes the byte encoding and AAD construction. It uses fixed values solely for conformance tests; production implementations MUST use cryptographically random DEKs and nonces.

| Input | Hex / value |
|---|---|
| KEK | `000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f` |
| DEK | `202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f` |
| Key ID | `test-kek-01` |
| Credential ref | `cred_test_001` |
| Plaintext | UTF-8 `vector-secret` |
| Payload nonce | `000102030405060708090a0b` |
| Wrapped-DEK nonce | `0c0d0e0f1011121314151617` |
| Format version / suite | `01 / 01` |

Expected wrapped DEK (base64):

```
uN9L+1tT2nQfA2L+vaYIyGUy393CSA2do5vA29id/sX1MPlaJ3gj/5GVkk1qpywT
```

Expected payload ciphertext (base64):

```
Kjc+0yVHxp/ZmrujUoacoIUIzq8seTk1t1l6cP0=
```

Expected complete envelope (base64; 130 bytes):

```
UFJJREVDUkQBAQALAAECAwQFBgcICQoLDA0ODxAREhMUFRYXADAAAAAddGVzdC1rZWstMDG430v7W1PadB8DYv69pgjIZTLf3cJIDZ2jm8Db2J3+xfUw+VoneCP/kZWSTWqnLBMqNz7TJUfGn9mau6NShpyghQjOryx5OTW3WXpw/Q==
```

Implementations MUST verify that the complete envelope decodes to exactly 130 bytes, parses to the declared fields, decrypts to `vector-secret` with the supplied KEK and credential reference, and fails when the credential reference or any authenticated byte is changed.

## 8. Implementation boundary

The format is independent of key custody. The AI Module may implement the codec and AEAD operations, but production KEK retrieval, authorization, provisioning, rotation orchestration, backup, and recovery remain Host-owned as specified by ADR-017.

The current legacy AES-GCM storage format remains in use until a separately reviewed implementation PR adds the v1 codec, migration path, and tests. This specification alone does not change persisted data.
