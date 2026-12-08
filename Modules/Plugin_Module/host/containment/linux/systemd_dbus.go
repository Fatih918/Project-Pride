//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/godbus/dbus/v5"
)

const (
	systemBusSocketAddress  = "unix:path=/run/dbus/system_bus_socket"
	systemdBusName          = "org.freedesktop.systemd1"
	systemdManagerPath      = dbus.ObjectPath("/org/freedesktop/systemd1")
	systemdManagerInterface = "org.freedesktop.systemd1.Manager"
	dbusPropertiesInterface = "org.freedesktop.DBus.Properties"
	systemdUnitInterface    = "org.freedesktop.systemd1.Unit"
	systemdServiceInterface = "org.freedesktop.systemd1.Service"
)

var (
	ErrSystemdManagerUnavailable = errors.New("systemd manager is unavailable")
	ErrSystemdManagerChanged     = errors.New("systemd manager owner changed during read")
	ErrSystemdDBusProperty       = errors.New("invalid systemd D-Bus property")
)

// systemdDBusClient is deliberately narrow so manager responses can be tested
// without a live system bus. Implementations must address the manager by its
// unique bus owner after resolving the well-known systemd name.
type systemdDBusClient interface {
	getNameOwner(ctx context.Context, wellKnownName string) (string, error)
	getUnit(ctx context.Context, managerOwner, unitName string) (dbus.ObjectPath, error)
	getAll(ctx context.Context, managerOwner string, objectPath dbus.ObjectPath, interfaceName string) (map[string]dbus.Variant, error)
	close() error
}

// SystemdDBusUnitReader reads effective unit properties from the system
// manager over the system bus. It never reads unit files or writes manager
// state. Close releases its private D-Bus connection.
type SystemdDBusUnitReader struct {
	client systemdDBusClient
}

// NewSystemdDBusUnitReader connects only to the conventional system bus socket.
// It intentionally does not honor DBUS_SYSTEM_BUS_ADDRESS, which could redirect
// a privileged Host to an attacker-controlled bus.
func NewSystemdDBusUnitReader() (*SystemdDBusUnitReader, error) {
	conn, err := dbus.Connect(systemBusSocketAddress)
	if err != nil {
		return nil, fmt.Errorf("%w: connect to system bus: %v", ErrSystemdManagerUnavailable, err)
	}
	return &SystemdDBusUnitReader{client: &godbusSystemdClient{conn: conn}}, nil
}

func (reader *SystemdDBusUnitReader) Close() error {
	if reader == nil || reader.client == nil {
		return nil
	}
	return reader.client.close()
}

// ReadUnit resolves the manager's unique owner, reads the exact unit object,
// and verifies that the manager owner did not change during the property read.
func (reader *SystemdDBusUnitReader) ReadUnit(ctx context.Context, unitName string) (SystemdUnitSnapshot, error) {
	if ctx == nil || reader == nil || reader.client == nil {
		return SystemdUnitSnapshot{}, errors.New("systemd D-Bus reader requires context and client")
	}
	if !validSystemdServiceName(unitName) {
		return SystemdUnitSnapshot{}, fmt.Errorf("%w: unit name must identify a .service unit", ErrInvalidSystemdUnitSnapshot)
	}
	if err := ctx.Err(); err != nil {
		return SystemdUnitSnapshot{}, err
	}

	ownerBefore, err := reader.client.getNameOwner(ctx, systemdBusName)
	if err != nil {
		return SystemdUnitSnapshot{}, fmt.Errorf("%w: resolve systemd bus owner: %v", ErrSystemdManagerUnavailable, err)
	}
	if !strings.HasPrefix(ownerBefore, ":") || strings.ContainsAny(ownerBefore, " \t\r\n") {
		return SystemdUnitSnapshot{}, fmt.Errorf("%w: manager returned an invalid unique bus owner", ErrSystemdManagerUnavailable)
	}

	unitPath, err := reader.client.getUnit(ctx, ownerBefore, unitName)
	if err != nil {
		return SystemdUnitSnapshot{}, fmt.Errorf("resolve systemd unit %q: %w", unitName, err)
	}
	if !unitPath.IsValid() || unitPath == systemdManagerPath {
		return SystemdUnitSnapshot{}, fmt.Errorf("%w: manager returned an invalid unit object path", ErrInvalidSystemdUnitSnapshot)
	}

	unitProperties, err := reader.client.getAll(ctx, ownerBefore, unitPath, systemdUnitInterface)
	if err != nil {
		return SystemdUnitSnapshot{}, fmt.Errorf("read systemd Unit properties: %w", err)
	}
	serviceProperties, err := reader.client.getAll(ctx, ownerBefore, unitPath, systemdServiceInterface)
	if err != nil {
		return SystemdUnitSnapshot{}, fmt.Errorf("read systemd Service properties: %w", err)
	}

	ownerAfter, err := reader.client.getNameOwner(ctx, systemdBusName)
	if err != nil {
		return SystemdUnitSnapshot{}, fmt.Errorf("%w: recheck systemd bus owner: %v", ErrSystemdManagerUnavailable, err)
	}
	if ownerAfter != ownerBefore {
		return SystemdUnitSnapshot{}, ErrSystemdManagerChanged
	}
	if err := ctx.Err(); err != nil {
		return SystemdUnitSnapshot{}, err
	}

	name, err := requiredSystemdString(unitProperties, "Id")
	if err != nil {
		return SystemdUnitSnapshot{}, err
	}
	if name != unitName {
		return SystemdUnitSnapshot{}, fmt.Errorf("%w: manager returned unit identity %q for requested unit %q", ErrInvalidSystemdUnitSnapshot, name, unitName)
	}
	controlGroup, err := requiredSystemdStringAllowEmpty(unitProperties, "ControlGroup")
	if err != nil {
		return SystemdUnitSnapshot{}, err
	}
	activeState, err := requiredSystemdString(unitProperties, "ActiveState")
	if err != nil {
		return SystemdUnitSnapshot{}, err
	}
	delegate, err := requiredSystemdBool(serviceProperties, "Delegate")
	if err != nil {
		return SystemdUnitSnapshot{}, err
	}
	controllers, err := requiredSystemdStringSlice(serviceProperties, "DelegateControllers")
	if err != nil {
		return SystemdUnitSnapshot{}, err
	}
	mainPID, err := requiredSystemdUint32(serviceProperties, "MainPID")
	if err != nil {
		return SystemdUnitSnapshot{}, err
	}

	return SystemdUnitSnapshot{
		Name:                name,
		ControlGroup:        controlGroup,
		ActiveState:         activeState,
		MainPID:             mainPID,
		Delegate:            delegate,
		DelegateControllers: controllers,
	}, nil
}

func requiredSystemdString(properties map[string]dbus.Variant, name string) (string, error) {
	variant, ok := properties[name]
	if !ok {
		return "", fmt.Errorf("%w: property %s is missing", ErrSystemdDBusProperty, name)
	}
	value, ok := variant.Value().(string)
	if !ok || value == "" {
		return "", fmt.Errorf("%w: property %s must be a non-empty string", ErrSystemdDBusProperty, name)
	}
	return value, nil
}

func requiredSystemdStringAllowEmpty(properties map[string]dbus.Variant, name string) (string, error) {
	variant, ok := properties[name]
	if !ok {
		return "", fmt.Errorf("%w: property %s is missing", ErrSystemdDBusProperty, name)
	}
	value, ok := variant.Value().(string)
	if !ok {
		return "", fmt.Errorf("%w: property %s must be a string", ErrSystemdDBusProperty, name)
	}
	return value, nil
}

func requiredSystemdUint32(properties map[string]dbus.Variant, name string) (uint32, error) {
	variant, ok := properties[name]
	if !ok {
		return 0, fmt.Errorf("%w: property %s is missing", ErrSystemdDBusProperty, name)
	}
	value, ok := variant.Value().(uint32)
	if !ok {
		return 0, fmt.Errorf("%w: property %s must be uint32", ErrSystemdDBusProperty, name)
	}
	return value, nil
}

func requiredSystemdBool(properties map[string]dbus.Variant, name string) (bool, error) {
	variant, ok := properties[name]
	if !ok {
		return false, fmt.Errorf("%w: property %s is missing", ErrSystemdDBusProperty, name)
	}
	value, ok := variant.Value().(bool)
	if !ok {
		return false, fmt.Errorf("%w: property %s must be boolean", ErrSystemdDBusProperty, name)
	}
	return value, nil
}

func requiredSystemdStringSlice(properties map[string]dbus.Variant, name string) ([]string, error) {
	variant, ok := properties[name]
	if !ok {
		return nil, fmt.Errorf("%w: property %s is missing", ErrSystemdDBusProperty, name)
	}
	value, ok := variant.Value().([]string)
	if !ok {
		return nil, fmt.Errorf("%w: property %s must be an array of strings", ErrSystemdDBusProperty, name)
	}
	seen := make(map[string]struct{}, len(value))
	result := make([]string, 0, len(value))
	for _, item := range value {
		if item == "" {
			return nil, fmt.Errorf("%w: property %s contains an empty controller", ErrSystemdDBusProperty, name)
		}
		if _, exists := seen[item]; exists {
			return nil, fmt.Errorf("%w: property %s contains duplicate controller %q", ErrSystemdDBusProperty, name, item)
		}
		seen[item] = struct{}{}
		result = append(result, item)
	}
	return result, nil
}

type godbusSystemdClient struct {
	conn *dbus.Conn
}

func (client *godbusSystemdClient) getNameOwner(ctx context.Context, wellKnownName string) (string, error) {
	var owner string
	err := client.conn.BusObject().CallWithContext(
		ctx,
		"org.freedesktop.DBus.GetNameOwner",
		0,
		wellKnownName,
	).Store(&owner)
	return owner, err
}

func (client *godbusSystemdClient) getUnit(ctx context.Context, managerOwner, unitName string) (dbus.ObjectPath, error) {
	var unitPath dbus.ObjectPath
	err := client.conn.Object(managerOwner, systemdManagerPath).CallWithContext(
		ctx,
		systemdManagerInterface+".GetUnit",
		0,
		unitName,
	).Store(&unitPath)
	return unitPath, err
}

func (client *godbusSystemdClient) getAll(
	ctx context.Context,
	managerOwner string,
	objectPath dbus.ObjectPath,
	interfaceName string,
) (map[string]dbus.Variant, error) {
	var properties map[string]dbus.Variant
	err := client.conn.Object(managerOwner, objectPath).CallWithContext(
		ctx,
		dbusPropertiesInterface+".GetAll",
		0,
		interfaceName,
	).Store(&properties)
	return properties, err
}

func (client *godbusSystemdClient) close() error {
	return client.conn.Close()
}
