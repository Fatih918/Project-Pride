//go:build linux

package linux

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func newPayloadBrokerSecureTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(".", ".payload-broker-test-")
	if err != nil {
		t.Fatal(err)
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(absolute) })
	return absolute
}

func newPayloadBrokerSocketTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "pb-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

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
	dir := newPayloadBrokerSecureTempDir(t)
	path := filepath.Join(dir, "broker.json")
	config := PayloadBrokerProcessConfig{
		Version: 1, DatabasePath: "/var/lib/pride/plugin-runtime.sqlite",
		CgroupRoot: "/sys/fs/cgroup", HostUnit: "pride-host.service",
		IdentityFile:    "/etc/pride/payload-broker-identities.json",
		HostSessionFile: "/run/pride-host/session-id",
		SocketPath:      "/run/pride-payload-broker/broker.sock", BootstrapGID: 1200,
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
	dir := newPayloadBrokerSecureTempDir(t)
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
	path := filepath.Join(newPayloadBrokerSecureTempDir(t), "session-id")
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
	path := filepath.Join(newPayloadBrokerSecureTempDir(t), "identities.json")
	document := payloadBrokerIdentityFile{
		Version: 1,
		Identities: []payloadBrokerIdentityRecord{{
			InstanceID:     binding.Identity.InstanceID,
			PluginID:       string(binding.Identity.Artifact.PluginID),
			PluginVersion:  binding.Identity.Artifact.PluginVersion,
			ArtifactSHA256: binding.Identity.Artifact.SHA256,
			BootstrapUID:   1200, BootstrapGID: 1300, BootstrapSocketGID: 1200, PayloadUID: 1201, PayloadGID: 1201,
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
	if identity != (PayloadBrokerIdentity{BootstrapUID: 1200, BootstrapGID: 1300, PayloadUID: 1201, PayloadGID: 1201}) {
		t.Fatalf("identity = %+v", identity)
	}

	document.Identities[0].ArtifactSHA256 = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	encoded, _ = json.Marshal(document)
	writePayloadBrokerTestFile(t, path, string(encoded))
	if _, err := provider.ResolvePayloadBrokerIdentity(context.Background(), binding); !errors.Is(err, ErrPayloadBrokerBinding) {
		t.Fatalf("artifact mismatch error = %v", err)
	}
}

func TestFilePayloadBrokerIdentityProviderRejectsSocketGIDMismatch(t *testing.T) {
	binding := readySystemdPayloadBrokerBinding()
	path := filepath.Join(newPayloadBrokerSecureTempDir(t), "identities.json")
	document := payloadBrokerIdentityFile{
		Version: 1,
		Identities: []payloadBrokerIdentityRecord{{
			InstanceID:     binding.Identity.InstanceID,
			PluginID:       string(binding.Identity.Artifact.PluginID),
			PluginVersion:  binding.Identity.Artifact.PluginVersion,
			ArtifactSHA256: binding.Identity.Artifact.SHA256,
			BootstrapUID:   1200, BootstrapGID: 1300, BootstrapSocketGID: 1200,
			PayloadUID: 1201, PayloadGID: 1201,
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
	if _, err := provider.ResolvePayloadBrokerIdentity(context.Background(), binding); err != nil {
		t.Fatalf("valid primary/socket GID split rejected: %v", err)
	}
	document.Identities[0].BootstrapSocketGID = 1201
	encoded, _ = json.Marshal(document)
	writePayloadBrokerTestFile(t, path, string(encoded))
	if _, err := provider.ResolvePayloadBrokerIdentity(context.Background(), binding); !errors.Is(err, ErrPayloadBrokerBinding) {
		t.Fatalf("socket GID mismatch error=%v, want binding rejection", err)
	}
}

func TestFilePayloadBrokerIdentityProviderRejectsDuplicateAndSharedUID(t *testing.T) {
	binding := readySystemdPayloadBrokerBinding()
	record := payloadBrokerIdentityRecord{
		InstanceID:     binding.Identity.InstanceID,
		PluginID:       string(binding.Identity.Artifact.PluginID),
		PluginVersion:  binding.Identity.Artifact.PluginVersion,
		ArtifactSHA256: binding.Identity.Artifact.SHA256,
		BootstrapUID:   1200, BootstrapGID: 1300, BootstrapSocketGID: 1200, PayloadUID: 1200, PayloadGID: 1201,
	}
	path := filepath.Join(newPayloadBrokerSecureTempDir(t), "identities.json")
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

func TestSystemdActivatedPayloadBrokerListenerAdoptsExactSocket(t *testing.T) {
	const helperEnv = "PRIDE_PAYLOAD_BROKER_SOCKET_ACTIVATION_HELPER"
	if os.Getenv(helperEnv) == "1" {
		socketPath := os.Getenv("PRIDE_PAYLOAD_BROKER_SOCKET_PATH")
		t.Setenv("LISTEN_PID", strconv.Itoa(os.Getpid()))
		t.Setenv("LISTEN_FDS", "1")
		adopted, err := systemdActivatedPayloadBrokerListenerFor(socketPath, uint32(os.Getuid()), uint32(os.Getgid()))
		if err != nil {
			t.Fatal(err)
		}
		adopted.SetUnlinkOnClose(false)
		if err := adopted.Close(); err != nil {
			t.Fatal(err)
		}
		return
	}

	dir := newPayloadBrokerSocketTempDir(t)
	socketPath := filepath.Join(dir, "broker.sock")
	original, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	original.SetUnlinkOnClose(false)
	defer original.Close()
	if err := os.Chmod(socketPath, 0660); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(socketPath, os.Getuid(), os.Getgid()); err != nil {
		t.Fatal(err)
	}
	socketFile, err := original.File()
	if err != nil {
		t.Fatal(err)
	}
	defer socketFile.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSystemdActivatedPayloadBrokerListenerAdoptsExactSocket$")
	command.ExtraFiles = []*os.File{socketFile}
	command.Env = append(os.Environ(),
		helperEnv+"=1",
		"PRIDE_PAYLOAD_BROKER_SOCKET_PATH="+socketPath,
	)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("socket activation helper failed: %v\n%s", err, output)
	}
}
