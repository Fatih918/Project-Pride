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
absolute ControlGroup before evidence can be collected. The adapter uses
`github.com/godbus/dbus/v5`.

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

## Live D-Bus integration test

The opt-in integration test connects to the real conventional system bus and
reads one explicitly selected service unit without changing manager or cgroup
state. Run it on a Linux host with systemd and the system bus available:

```sh
PRIDE_SYSTEMD_INTEGRATION=1 PRIDE_SYSTEMD_TEST_UNIT=your-host.service \
  go test ./host/containment/linux -run '^TestSystemdDBusUnitReaderLiveSystemBus$' -count=1
```

The test deliberately sets `DBUS_SYSTEM_BUS_ADDRESS` to an invalid alternate
address before constructing the reader. This verifies that the implementation
continues to use `/run/dbus/system_bus_socket`. The selected unit must be an
exact `.service` name and should be a trusted test fixture; the test only reads
its manager-reported properties. When the opt-in variable is absent, the test
is skipped.

This integration test verifies live D-Bus connectivity and property decoding
only. It does not prove delegated nested-cgroup ownership, pre-execution
placement, Host-termination cleanup, or payload control isolation.

## Remaining mandatory gates

The adapter's deterministic tests and this opt-in live D-Bus test do not close
the containment proof. Separate integration fixtures are still required for:

- Host ownership of per-runtime outer cgroups and Bootstrap-only delegation of
  a nested payload subtree;
- placement before the first instruction of Bootstrap or payload;
- preventing payload access to cgroup control files and inherited descriptors;
- cleanup of all nested runtime cgroups after Host termination;
- effective resource and authority enforcement on the minimum supported
  systemd/kernel baseline.

The runtime activation authorizer remains deny-by-default until those
properties are independently demonstrated.
