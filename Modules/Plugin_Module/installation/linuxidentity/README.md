# Linux payload broker identity provisioning

`linuxidentity.Provisioner` is the account-provisioning primitive for the
Linux systemd-service payload broker.

## Input trust boundary

The caller must provide a complete inventory of **already verified and
installed** runtime identities from the Host's trusted installation records.
Do not build this input from Plugin manifests, discovery output, user-supplied
JSON, or a request from Bootstrap. The input includes the immutable runtime
instance ID, verified Plugin ID/version, and the verified artifact SHA-256.

## Account model

For each runtime instance the provisioner creates two distinct system users:

- `pride-b-<instance-hash>`: Bootstrap identity, non-login, no home, member
  of the shared `pride-bootstrap` socket-access group, with its own private
  primary group.
- `pride-p-<instance-hash>`: Payload identity, non-login, no home, with its
  own private primary group and no Bootstrap socket group membership.

The account names are deterministic hashes of the runtime instance ID, not
Plugin-controlled names. The shared `pride-bootstrap` GID is resolved from
the local group database and becomes the broker configuration's
`bootstrap_gid`. Bootstrap UIDs and Payload UIDs are resolved from the local
account database; they are never hard-coded.

The generated version-1 assignment document matches the schema consumed by
`PayloadBrokerHostStatePublisher`. It is atomically replaced as a root-owned
mode-0600 file. The publisher later projects only exact current READY runtime
bindings into the broker's separate identity snapshot.

## Failure and lifecycle behavior

- Existing accounts are accepted only when their local passwd records match
  the expected no-login shell and `/nonexistent` home, their private primary
  group matches, and their complete supplementary group set is exact:
  Bootstrap may have only its private primary group plus
  `pride-bootstrap`; Payload may have only its private primary group. Extra
  groups, including privileged groups such as `sudo` or `wheel`, are rejected.
- Local NSS `files` records are used for account/group lookup; remote LDAP or
  other NSS identities are not accepted as installer-created accounts.
- Provisioning is serialized within one Provisioner instance and is
  idempotent for matching accounts.
- If a later account or assignment publication fails, already-created system
  accounts are intentionally retained. They are not published as authorized
  identities unless the complete assignment file is successfully written.
  Orphan-account reclamation requires a separate reference-aware uninstall
  workflow; this provisioner never guesses that an account is unused.
- The caller must run provisioning with sufficient privileges to create
  system accounts and atomically write the root-owned assignment file.
- This is a reusable installation primitive, not yet wired to a standalone
  application Host installer. The installer integration must hold its
  installation lock and call this only after verified installation metadata
  is durable.

## Explicit non-goals

This does not implement account deletion, upgrade/uninstall orchestration,
systemd unit installation/activation, Host startup publication, Bootstrap
process launch, or Plugin activation. The broker remains deny-by-default
until those lifecycle paths are integrated and validated.
