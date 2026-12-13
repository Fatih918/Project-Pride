# Host credential reference authorization

The authorization package implements the mandatory `credentialkeys.Authorizer`
contract for the Linux Host credential lifecycle.

## Policy

Every authorization decision is an exact match on:

- Host-resolved installation ID;
- Host-resolved workload ID;
- the supported `AI_CREDENTIAL_STORAGE` purpose; and
- the exact credential reference.

A grant is not inferred from the credential reference's string format. Current
AI Module references use opaque `cred_<UUID>` identifiers; that format does
not encode an installation or owner and therefore cannot establish ownership.
The Host must receive an explicit grant from trusted lifecycle/control-plane
code after it has independently established the resource's ownership.

The ephemeral process registration ID is validated as evidence that the
principal passed through Host identity resolution, but is not part of the
grant key. This lets a newly launched process for the same installation and
workload retain its resource grants after Host restart, while the process
registration itself must always be re-established from fresh OS evidence.

## Control-plane boundary

`GrantCredentialRef` and `RevokeCredentialRef` are Host-internal control-plane
operations. They must never be exposed through workload-facing RPCs. The
caller must derive the principal from the Host registry and establish the
credential reference's ownership before granting it.

The current implementation is in-memory. It fails closed after Host restart
until trusted Host startup/reconciliation code rehydrates grants from an
authoritative ownership source. It does not persist grants, discover ownership
from the AI Module SQLite database, or support cross-workload sharing unless
the Host explicitly grants the same reference to each workload.

## Atomic snapshot replacement

`ReplaceGrants` validates a complete snapshot before changing policy, then
swaps the in-memory grant map under one write lock. Readers therefore observe
either the previous complete snapshot or the next complete snapshot, never a
partially applied set. Invalid or canceled replacements leave the previous
snapshot unchanged. An empty snapshot intentionally revokes every grant.

This is a projection primitive only. It does not read the ownership ledger,
perform reconciliation, serialize ledger mutations, or make stale snapshots
safe. The future lifecycle coordinator must be the exclusive writer of ledger
state and must coordinate snapshot publication with state transitions. Until
that coordinator exists, do not use `ReplaceGrants` as an independent
reconciliation mechanism.

## Limitations and next gates

- No grant persistence or reconciliation is implemented.
- No IPC server currently invokes this authorizer with a registry-resolved
  principal.
- No AI Module migration or production CredentialKeyService exposure is
  enabled.
- A grant's creation must be tied to trusted configuration/credential
  provisioning; accepting a grant request from the workload itself would
  defeat this boundary.
- Tests establish in-process policy behavior only, not end-to-end OS identity
  or deployment security.
