# Linux payload broker owner-death recovery

This package provides a concrete Linux systemd-service recovery process for
runtime generations left behind after the PRIDE Host exits unexpectedly.

## Privilege model

The Linux PRIDE Host runs as root. Native Plugin Bootstrap and Payload
processes remain unprivileged and use their separately provisioned runtime
UID/GID identities. Root privileges belong to the trusted Host and its
systemd-managed recovery path; they are never inherited by Plugin processes.

The recovery service is a narrow systemd oneshot. It is not a general-purpose
root command interface and accepts no caller-provided PID, cgroup path,
executable path, or arbitrary cgroup operation.

## Recovery sequence

1. systemd starts `pride-payload-recovery.service` as a dependency before
   `pride-host.service`.
2. Recovery acquires the same persistent `startup.RecoveryLock` used by the
   Host for its complete subsystem lifetime.
3. It requires the exact configured Host unit to be inactive, delegated, and
   to report the required `cpu`, `memory`, `pids`, and `io` controllers. A failed unit is accepted only when systemd confirms its main process is absent.
4. It lists only the latest durable cgroup binding for each runtime instance.
5. It recomputes each generation name from the immutable runtime identity,
   operation ID, Host session ID, and generation. The binding path must match
   the exact Host unit ControlGroup.
6. READY authority is changed to REVOKED before cleanup.
7. The concrete remover opens the trusted cgroup2 service root and generation
   directories with descriptor-relative no-follow traversal, writes only the
   generation's `cgroup.kill`, waits for recursive `cgroup.events populated=0`,
   verifies child cgroups are empty, and removes the known
   `bootstrap` and `payload-delegation/payload` tree.
8. The systemd unit identity and inactive state are re-read after cleanup.
9. Only then is durable `removed=1` evidence recorded. Failed cleanup remains
   REVOKED and is retried on the next Host start.

The recovery SQLite adapter requires schema version 2 and validates the
existing binding table. It performs no CREATE, ALTER, migration, or repair.
Normal broker request authorization remains separate and still requires an
active Host; this recovery path does not weaken that rule.

## Host storage and lock agreement

The Host and recovery service must use the same system-wide storage root. The
supplied systemd drop-in sets:

```ini
Environment=PRIDE_USER_DATA_DIR=/var/lib/pride
```

With the existing `storage.Layout`, the shared lock is therefore:

```
/var/lib/pride/Plugin_Storage/startup-recovery.lock
```

The Host composition must acquire that exact lock through
`startup.AcquireRecoveryLock` and retain it for the complete Host subsystem
lifetime. The recovery service uses the same API and path. Never remove or
replace this lock file while either process may be running.

## Installation

1. Build and install `cmd/pride-payload-recovery` as
   `/usr/libexec/pride/pride-payload-recovery`.
2. Install the root-owned, mode-0600 configuration at
   `/etc/pride/payload-recovery.json`, based on
   `deploy/systemd/payload-recovery.example.json`.
3. Ensure the Host database exists at the configured path, is root-owned,
   regular, single-link, and not group/world writable. Recovery opens it in
   read-write mode but does not create or migrate it.
4. Ensure `/var/lib/pride` and `Plugin_Storage` are root-owned private
   directories. The Host and recovery service must resolve the same lock path.
5. Install `pride-payload-recovery.service` and the supplied
   `pride-host.service.d/10-payload-recovery.conf` drop-in, then run
   `systemctl daemon-reload`.

The Host service must run as root, use `KillMode=control-group`, and use the same `PRIDE_USER_DATA_DIR`. This makes systemd terminate any remaining Host-unit processes on failure before the recovery oneshot is allowed to proceed.
The recovery unit is a oneshot without `RemainAfterExit`, so it runs again
for subsequent Host starts. A recovery failure prevents the dependent Host
service from starting.

## Explicit limits

- This recovery implementation covers Linux systemd-service deployment only.
- It does not authorize Plugin activation or implement the Bootstrap-to-Payload
  launch boundary.
- It does not delete OS accounts or installed Plugin artifacts.
- It does not recover desktop-mode cgroups.
- It requires a working systemd D-Bus connection and a unified cgroup v2
  hierarchy with the configured Host unit's delegated controllers.
- The application-level Host executable must still use the documented
  startup/runtime composition APIs and hold the shared recovery lock.
