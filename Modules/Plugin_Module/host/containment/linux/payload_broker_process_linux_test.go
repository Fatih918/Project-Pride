//go:build linux

package linux

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writePayloadBrokerTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadPayloadBrokerProcessConfigRequiresStrictRootOwnedConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "broker.json")
	config := PayloadBrokerProcessConfig{
		Version: 1, DatabasePath: "/var/lib/pride/plugin-runtime.sqlite",
		CgroupRoot: "/sys/fs/cgroup", HostUnit: "pride-host.service",
		IdentityFile: "/etc/pride/payload-broker-identities.json",
		HostSessionFile: "/run/pride-host/session-id",
		SocketPath: "/run/pride-payload-broker/broker.sock", BootstrapGID: 1200,
	}
	encoded, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	writePayloadBrokerTestFile(t, path, string(encoded))
	loaded, err := loadPayloadBrokerProcessConfig(path, uint32(os.Getuid()))
	if err != nil {
		t.Fatal(err)
	}
	if loaded != config {
		t.Fatalf("loaded config = %+v, want %+v", loaded, config)
	}

	writePayloadBrokerTestFile(t, path, string(encoded)+` {}`)
	if _, err := loadPayloadBrokerProcessConfig(path, uint32(os.Getuid())); !errors.Is(err, ErrPayloadBrokerProcess) {
		t.Fatalf("trailing JSON error = %v, want process config rejection", err)
	}
}

func TestLoadPayloadBrokerProcessConfigRejectsWritableOrSymlinkedFiles(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	writePayloadBrokerTestFile(t, target, `{"version":1}`)
	writable := filepath.Join(dir, "writable.json")
	writePayloadBrokerTestFile(t, writable, `{"version":1}`)
	if err := os.Chmod(writable, 0640); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPayloadBrokerProcessConfig(writable, uint32(os.Getuid())); !errors.Is(err, ErrPayloadBrokerTrustedFile) {
		t.Fatalf("writable config error = %v", err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPayloadBrokerProcessConfig(link, uint32(os.Getuid())); !errors.Is(err, ErrPayloadBrokerTrustedFile) {
		t.Fatalf("symlink config error = %v", err)
	}
}

func TestFilePayloadBrokerHostSessionProviderReadsCurrentSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session-id")
	writePayloadBrokerTestFile(t, path, "session-1\n")
	provider, err := NewFilePayloadBrokerHostSessionProvider(path, uint32(os.Getuid()))
	if err != nil {
		t.Fatal(err)
	}
	session, err := provider.CurrentHostSessionID(context.Background())
	if err != nil || session != "session-1" {
		t.Fatalf("session = %q, error = %v", session, err)
	}
	writePayloadBrokerTestFile(t, path, "session-2\n")
	session, err = provider.CurrentHostSessionID(context.Background())
	if err != nil || session != "session-2" {
		t.Fatalf("updated session = %q, error = %v", session, err)
	}
}

func TestFilePayloadBrokerIdentityProviderBindsIdentityToArtifact(t *testing.T) {
	binding := readySystemdPayloadBrokerBinding()
	path := filepath.Join(t.TempDir(), "identities.json")
	document := payloadBrokerIdentityFile{
		Version: 1,
		Identities: []payloadBrokerIdentityRecord{{
			InstanceID: binding.Identity.InstanceID,
			PluginID: binding.Identity.Artifact.PluginID,
			PluginVersion: binding.Identity.Artifact.PluginVersion,
			ArtifactSHA256: binding.Identity.Artifact.SHA256,
			BootstrapUID: 1200, BootstrapGID: 1200, PayloadUID: 1201, PayloadGID: 1201,
		}},
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	writePayloadBrokerTestFile(t, path, string(encoded))
	provider, err := NewFilePayloadBrokerIdentityProvider(path, uint32(os.Getuid()), 1200)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := provider.ResolvePayloadBrokerIdentity(context.Background(), binding)
	if err != nil {
		t.Fatal(err)
	}
	if identity != (PayloadBrokerIdentity{BootstrapUID: 1200, BootstrapGID: 1200, PayloadUID: 1201, PayloadGID: 1201}) {
		t.Fatalf("identity = %+v", identity)
	}

	document.Identities[0].ArtifactSHA256 = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	encoded, _ = json.Marshal(document)
	writePayloadBrokerTestFile(t, path, string(encoded))
	if _, err := provider.ResolvePayloadBrokerIdentity(context.Background(), binding); !errors.Is(err, ErrPayloadBrokerBinding) {
		t.Fatalf("artifact mismatch error = %v", err)
	}
}

func TestFilePayloadBrokerIdentityProviderRejectsDuplicateAndSharedUID(t *testing.T) {
	binding := readySystemdPayloadBrokerBinding()
	record := payloadBrokerIdentityRecord{
		InstanceID: binding.Identity.InstanceID,
		PluginID: binding.Identity.Artifact.PluginID,
		PluginVersion: binding.Identity.Artifact.PluginVersion,
		ArtifactSHA256: binding.Identity.Artifact.SHA256,
		BootstrapUID: 1200, BootstrapGID: 1200, PayloadUID: 1200, PayloadGID: 1201,
	}
	path := filepath.Join(t.TempDir(), "identities.json")
	document := payloadBrokerIdentityFile{Version: 1, Identities: []payloadBrokerIdentityRecord{record}}
	encoded, _ := json.Marshal(document)
	writePayloadBrokerTestFile(t, path, string(encoded))
	provider, err := NewFilePayloadBrokerIdentityProvider(path, uint32(os.Getuid()), 1200)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.ResolvePayloadBrokerIdentity(context.Background(), binding); !errors.Is(err, ErrPayloadBrokerBinding) {
		t.Fatalf("shared UID error = %v", err)
	}

	document.Identities = append(document.Identities, record)
	encoded, _ = json.Marshal(document)
	writePayloadBrokerTestFile(t, path, string(encoded))
	if _, err := provider.ResolvePayloadBrokerIdentity(context.Background(), binding); !errors.Is(err, ErrPayloadBrokerTrustedFile) {
		t.Fatalf("duplicate identity error = %v", err)
	}
}

func TestFixedPayloadBrokerSystemdReaderRejectsOtherUnits(t *testing.T) {
	reader := fixedPayloadBrokerSystemdUnitReader{
		unitName: "pride-host.service",
		reader: payloadBrokerSystemdReaderStub{snapshot: SystemdUnitSnapshot{
			Name: "pride-host.service", ActiveState: "active",
		}},
	}
	if _, err := reader.ReadUnit(context.Background(), "other.service"); !errors.Is(err, ErrPayloadBrokerBinding) {
		t.Fatalf("other unit error = %v", err)
	}
	if _, err := reader.ReadUnit(context.Background(), "pride-host.service"); err != nil {
		t.Fatalf("configured unit read error = %v", err)
	}
}

func TestSystemdActivatedPayloadBrokerListenerRejectsMissingActivation(t *testing.T) {
	t.Setenv("LISTEN_PID", "")
	t.Setenv("LISTEN_FDS", "")
	if _, err := systemdActivatedPayloadBrokerListener("/run/pride-payload-broker/broker.sock", 1200); !errors.Is(err, ErrPayloadBrokerProcess) {
		t.Fatalf("missing activation error = %v", err)
	}
}
