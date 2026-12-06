# Trusted systemd unit reader boundary

The Linux systemd feasibility profile needs live manager evidence, not unit-file
intent. This phase introduces a narrow read-only boundary:

- `SystemdUnitReader` queries the exact service unit from the live manager.
- `SystemdUnitSnapshot` carries the manager-read unit name, ControlGroup,
  ActiveState, Delegate, and DelegateControllers properties.
- `CollectSystemdEvidence` validates the requested unit and maps only those
  properties to evidence they can establish.

## Trust requirements

The reader implementation must be owned by trusted Host composition and must
query the live systemd manager (the intended implementation is the system bus
and systemd unit D-Bus properties). It must not parse a unit file and treat
configured values as effective runtime state. It must not accept unit names or
property values from Plugin metadata or runtime requests.

This phase includes a read-only system-bus D-Bus adapter. It connects only to
`/run/dbus/system_bus_socket`, deliberately ignores `DBUS_SYSTEM_BUS_ADDRESS`,
resolves the systemd well-known name to a unique owner, performs all manager
calls against that owner, and verifies the owner remains unchanged after the
property reads. It reads `Id`, `ControlGroup`, and `ActiveState` from the Unit
interface, plus `Delegate` and `DelegateControllers` from the Service interface.
Missing properties, wrong D-Bus types, duplicate/empty controller entries, and
manager-owner changes fail closed. An empty ControlGroup is accepted only as a
manager-reported value for a non-active unit; active units require a clean,
absolute ControlGroup before evidence can be collected. The adapter uses `github.com/godbus/dbus/v5`.

## Deliberately unknown evidence

A systemd unit property snapshot cannot establish:

- Host ownership of per-runtime outer cgroups;
- Bootstrap's exclusive authority over a nested payload subtree;
- placement before the first instruction of Bootstrap or payload;
- whether payload code can reach cgroupfs or inherited control descriptors;
- whether systemd cleans every nested runtime cgroup after Host failure;
- effective resource, filesystem, network, namespace, and syscall enforcement.

Those facts remain `unknown`. In particular, `Delegate=true` and a complete
`DelegateControllers` list are not sufficient to authorize activation.

## Next implementation gate

The adapter is covered by deterministic tests using a fake D-Bus client. The
remaining gate is Linux integration testing against the minimum supported
systemd/kernel baseline, including actual system-bus property behavior, Host
termination, and nested-cgroup cleanup. The runtime activation authorizer
remains deny-by-default.
