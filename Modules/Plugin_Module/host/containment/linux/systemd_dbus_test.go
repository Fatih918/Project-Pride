//go:build linux

package linux

import (
	"context"
	"errors"
	"testing"

	"github.com/godbus/dbus/v5"
)

type fakeSystemdDBusClient struct {
	owners       []string
	ownerCalls   int
	unitPath     dbus.ObjectPath
	unitName     string
	unitProps    map[string]dbus.Variant
	serviceProps map[string]dbus.Variant
	unitErr      error
	unitPropsErr error
	serviceErr   error
}

func (client *fakeSystemdDBusClient) getNameOwner(context.Context, string) (string, error) {
	if client.ownerCalls >= len(client.owners) {
		return "", errors.New("unexpected owner lookup")
	}
	owner := client.owners[client.ownerCalls]
	client.ownerCalls++
	return owner, nil
}

func (client *fakeSystemdDBusClient) getUnit(_ context.Context, _, unitName string) (dbus.ObjectPath, error) {
	client.unitName = unitName
	return client.unitPath, client.unitErr
}

func (client *fakeSystemdDBusClient) getAll(_ context.Context, _ string, _ dbus.ObjectPath, interfaceName string) (map[string]dbus.Variant, error) {
	switch interfaceName {
	case systemdUnitInterface:
		return client.unitProps, client.unitPropsErr
	case systemdServiceInterface:
		return client.serviceProps, client.serviceErr
	default:
		return nil, errors.New("unexpected interface")
	}
}

func (client *fakeSystemdDBusClient) close() error { return nil }

func validSystemdDBusClient() *fakeSystemdDBusClient {
	return &fakeSystemdDBusClient{
		owners:   []string{":1.42", ":1.42"},
		unitPath: dbus.ObjectPath("/org/freedesktop/systemd1/unit/pride_2dhost_2eservice"),
		unitProps: map[string]dbus.Variant{
			"Id":           dbus.MakeVariant("pride-host.service"),
			"ControlGroup": dbus.MakeVariant("/system.slice/pride-host.service"),
			"ActiveState":  dbus.MakeVariant("active"),
		},
		serviceProps: map[string]dbus.Variant{
			"MainPID":             dbus.MakeVariant(uint32(0)),
			"Delegate":            dbus.MakeVariant(true),
			"DelegateControllers": dbus.MakeVariant([]string{"cpu", "memory", "pids", "io"}),
		},
	}
}

func TestSystemdDBusUnitReaderReadsExactManagerProperties(t *testing.T) {
	client := validSystemdDBusClient()
	reader := &SystemdDBusUnitReader{client: client}

	snapshot, err := reader.ReadUnit(context.Background(), "pride-host.service")
	if err != nil {
		t.Fatal(err)
	}
	if client.unitName != "pride-host.service" {
		t.Fatalf("requested unit = %q", client.unitName)
	}
	if snapshot.Name != "pride-host.service" ||
		snapshot.ControlGroup != "/system.slice/pride-host.service" ||
		snapshot.ActiveState != "active" ||
		snapshot.MainPID != 0 ||
		!snapshot.Delegate ||
		len(snapshot.DelegateControllers) != 4 {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
}

func TestSystemdDBusUnitReaderRejectsManagerOwnerChange(t *testing.T) {
	client := validSystemdDBusClient()
	client.owners = []string{":1.42", ":1.43"}

	_, err := (&SystemdDBusUnitReader{client: client}).ReadUnit(context.Background(), "pride-host.service")
	if !errors.Is(err, ErrSystemdManagerChanged) {
		t.Fatalf("error = %v, want ErrSystemdManagerChanged", err)
	}
}

func TestSystemdDBusUnitReaderRejectsInvalidUnitIdentity(t *testing.T) {
	client := validSystemdDBusClient()
	client.unitProps["Id"] = dbus.MakeVariant("other.service")

	_, err := (&SystemdDBusUnitReader{client: client}).ReadUnit(context.Background(), "pride-host.service")
	if !errors.Is(err, ErrInvalidSystemdUnitSnapshot) {
		t.Fatalf("error = %v, want ErrInvalidSystemdUnitSnapshot", err)
	}
}

func TestSystemdDBusUnitReaderRejectsMalformedProperties(t *testing.T) {
	tests := []struct {
		name string
		edit func(*fakeSystemdDBusClient)
	}{
		{
			name: "missing ControlGroup",
			edit: func(client *fakeSystemdDBusClient) {
				delete(client.unitProps, "ControlGroup")
			},
		},
		{
			name: "wrong ActiveState type",
			edit: func(client *fakeSystemdDBusClient) {
				client.unitProps["ActiveState"] = dbus.MakeVariant(true)
			},
		},
		{
			name: "missing MainPID",
			edit: func(client *fakeSystemdDBusClient) {
				delete(client.serviceProps, "MainPID")
			},
		},
		{
			name: "wrong MainPID type",
			edit: func(client *fakeSystemdDBusClient) {
				client.serviceProps["MainPID"] = dbus.MakeVariant("0")
			},
		},
		{
			name: "wrong Delegate type",
			edit: func(client *fakeSystemdDBusClient) {
				client.serviceProps["Delegate"] = dbus.MakeVariant("yes")
			},
		},
		{
			name: "wrong controller type",
			edit: func(client *fakeSystemdDBusClient) {
				client.serviceProps["DelegateControllers"] = dbus.MakeVariant("cpu memory")
			},
		},
		{
			name: "duplicate controller",
			edit: func(client *fakeSystemdDBusClient) {
				client.serviceProps["DelegateControllers"] = dbus.MakeVariant([]string{"cpu", "cpu"})
			},
		},
		{
			name: "empty controller",
			edit: func(client *fakeSystemdDBusClient) {
				client.serviceProps["DelegateControllers"] = dbus.MakeVariant([]string{"cpu", ""})
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := validSystemdDBusClient()
			test.edit(client)

			_, err := (&SystemdDBusUnitReader{client: client}).ReadUnit(context.Background(), "pride-host.service")
			if !errors.Is(err, ErrSystemdDBusProperty) {
				t.Fatalf("error = %v, want ErrSystemdDBusProperty", err)
			}
		})
	}
}

func TestSystemdDBusUnitReaderRejectsMissingServiceProperties(t *testing.T) {
	client := validSystemdDBusClient()
	client.serviceErr = errors.New("unknown interface")

	_, err := (&SystemdDBusUnitReader{client: client}).ReadUnit(context.Background(), "pride-host.service")
	if err == nil {
		t.Fatal("expected Service property read failure")
	}
}

func TestSystemdDBusUnitReaderHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	client := validSystemdDBusClient()
	_, err := (&SystemdDBusUnitReader{client: client}).ReadUnit(ctx, "pride-host.service")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if client.ownerCalls != 0 {
		t.Fatalf("owner lookups = %d, want 0", client.ownerCalls)
	}
}

func TestSystemdDBusUnitReaderRejectsInvalidUnitName(t *testing.T) {
	client := validSystemdDBusClient()
	_, err := (&SystemdDBusUnitReader{client: client}).ReadUnit(context.Background(), "../pride-host.service")
	if !errors.Is(err, ErrInvalidSystemdUnitSnapshot) {
		t.Fatalf("error = %v, want ErrInvalidSystemdUnitSnapshot", err)
	}
	if client.ownerCalls != 0 {
		t.Fatalf("owner lookups = %d, want 0", client.ownerCalls)
	}
}

func TestSystemdDBusUnitReaderAllowsEmptyControlGroupForInactiveUnit(t *testing.T) {
	client := validSystemdDBusClient()
	client.unitProps["ControlGroup"] = dbus.MakeVariant("")
	client.unitProps["ActiveState"] = dbus.MakeVariant("inactive")

	snapshot, err := (&SystemdDBusUnitReader{client: client}).ReadUnit(context.Background(), "pride-host.service")
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.ControlGroup != "" || snapshot.ActiveState != "inactive" {
		t.Fatalf("unexpected inactive snapshot: %+v", snapshot)
	}
}
