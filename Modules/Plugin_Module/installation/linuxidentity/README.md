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
Plugin-controlled names. The shared `pride-bootstrap` GID is resolved from the local group database and
becomes the broker configuration's `bootstrap_gid`, which controls socket
group ownership and access. Each Bootstrap account also has a distinct private
primary GID. The assignment document stores that primary GID as
`bootstrap_gid` (the GID returned by kernel `SO_PEERCRED`) and the shared
socket group separately as `bootstrap_socket_gid`. Bootstrap UIDs and
Payload UIDs are resolved from the local account database; they are never
hard-coded.

The generated version-2 assignment document is atomically replaced as a
root-owned mode-0600 file. The publisher validates the socket GID against the
broker config, then projects only exact current READY runtime bindings into
the broker's version-1 identity snapshot while preserving both GIDs.

## Installer lifecycle coordinator

`NewInstallationLifecycleCoordinator` composes the trusted runtime inventory,
the shared installation operation lock, `Provisioner`, and the broker config
updater. The SQLite `LifecycleRepository` already implements
`RuntimeInventory.ListRuntimeIdentities`; that query verifies each persisted
runtime digest against the immutable installed-version record and returns a
deterministic, bounded inventory.

The coordinator performs this sequence while holding the installation lock:

1. Read the persisted runtime identities; caller-supplied manifests or
   Bootstrap requests are not accepted as inventory sources.
2. Validate and provision the per-runtime Bootstrap/Payload accounts.
3. Atomically publish the assignment snapshot.
4. Resolve the actual shared `pride-bootstrap` GID and atomically update only
   `bootstrap_gid` in the root-owned broker configuration.
5. Release the installation lock.

When a Bootstrap account is no longer present in the verified runtime inventory,
the provisioner validates its reserved deterministic account name and complete
non-login/private-group profile, then removes only its membership in
`pride-bootstrap`. The OS account and private primary group remain intact.
The lifecycle repository removes a runtime identity only after the exact
runtime is confirmed STOPPED; the broker's own READY binding/session checks
remain the authorization boundary. This revokes stale socket access without
guessing that an OS account is safe to delete.

Configure `installation/application.Service` with the same
`installation.OperationLock` instance/path so install and update operations
cannot race account reconciliation. The lock path must be a dedicated,
root-owned installer lock path; do not reuse the Host's process-lifetime
startup recovery lock. The broker config file must already exist, be root
owned, regular, single-link, and mode `0600`. The updater rejects symlinks,
unknown JSON fields, malformed settings, and unsafe parent directories.

If assignment publication fails, broker configuration is not changed. If
broker config publication fails after assignment publication, the broker may
have a stale configured GID; requests fail closed because the configured GID
does not match the new assignments. The coordinator does not restart the
broker service. Service activation/restart ordering remains an installer
composition responsibility.

The current repository has no standalone Host installer composition entry
point. This coordinator is a concrete reusable lifecycle component; the Host
installer must construct it with the live SQLite lifecycle repository, a
dedicated lock path, the Provisioner, and the broker config updater.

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
- Accounts absent from the authoritative runtime inventory lose only
  `pride-bootstrap` supplementary membership after their existing account
  profile is revalidated. Accounts and private groups are not deleted.
  Orphan-account reclamation requires a separate reference-aware uninstall
  workflow; this provisioner never guesses that an account is safe to delete.
- The caller must run provisioning with sufficient privileges to create
  system accounts and atomically write the root-owned assignment file.

## Explicit non-goals

This does not implement account deletion, uninstall orchestration, systemd unit
installation/activation or restart, Host startup publication, Bootstrap
process launch, or Plugin activation. The broker remains deny-by-default
until those lifecycle paths are integrated and validated.
