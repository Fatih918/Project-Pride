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

This phase defines the interface and evidence mapping only. It does not yet
provide a D-Bus transport implementation. No new systemd dependency is added.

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

Implement a system-bus reader that obtains the declared properties from the
manager, verifies manager identity and property types, and fails closed on
missing or malformed values. Then add Linux integration tests against the
minimum supported systemd/kernel baseline, including Host termination and
nested-cgroup cleanup. The runtime activation authorizer remains deny-by-default.
