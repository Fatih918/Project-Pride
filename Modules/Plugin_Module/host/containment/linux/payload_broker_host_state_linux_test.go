//go:build linux

package linux

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPayloadBrokerHostStatePublisherPublishesOnlyCurrentReadySystemdBindings(t *testing.T) {
	store := newTestBindingStore(t)
	binding := validTestBinding(DeploymentSystemdService)
	binding.HostSessionID = "hs_current"
	if err := store.Create(context.Background(), binding); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ownerUID := uint32(os.Getuid())
	sessionPath := filepath.Join(dir, "session-id")
	identityPath := filepath.Join(dir, "identities.json")
	assignmentPath := filepath.Join(dir, "assignments.json")
	assignment := payloadBrokerAssignmentFile{Version: 2, Identities: []payloadBrokerIdentityRecord{{
		InstanceID: binding.Identity.InstanceID, PluginID: string(binding.Identity.Artifact.PluginID),
		PluginVersion: binding.Identity.Artifact.PluginVersion, ArtifactSHA256: binding.Identity.Artifact.SHA256,
		BootstrapUID: 1201, BootstrapGID: 1300, BootstrapSocketGID: 1200, PayloadUID: 1202, PayloadGID: 1202,
	}}}
	assignmentBytes, err := json.Marshal(assignment)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(assignmentPath, assignmentBytes, 0600); err != nil {
		t.Fatal(err)
	}
	publisher, err := NewPayloadBrokerHostStatePublisher(store, sessionPath, identityPath, assignmentPath, ownerUID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := publisher.Publish(context.Background(), "hs_current")
	if err != nil {
		t.Fatal(err)
	}
	if result.HostSessionID != "hs_current" || result.PublishedRuntime != 1 {
		t.Fatalf("publication=%+v", result)
	}
	session, err := os.ReadFile(sessionPath)
	if err != nil || string(session) != "hs_current\n" {
		t.Fatalf("session file=%q err=%v", session, err)
	}
	publishedBytes, err := os.ReadFile(identityPath)
	if err != nil {
		t.Fatal(err)
	}
	var published payloadBrokerIdentityFile
	if err := json.Unmarshal(publishedBytes, &published); err != nil {
		t.Fatal(err)
	}
	if published.Version != 1 || len(published.Identities) != 1 ||
		published.Identities[0].InstanceID != binding.Identity.InstanceID {
		t.Fatalf("published identity snapshot=%+v", published)
	}
	for _, path := range []string{sessionPath, identityPath} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("%s mode=%#o want 0600", path, info.Mode().Perm())
		}
	}
	provider, err := NewFilePayloadBrokerIdentityProvider(identityPath, ownerUID, 1200)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := provider.ResolvePayloadBrokerIdentity(context.Background(), binding)
	if err != nil {
		t.Fatal(err)
	}
	if identity != (PayloadBrokerIdentity{BootstrapUID: 1201, BootstrapGID: 1300, PayloadUID: 1202, PayloadGID: 1202}) {
		t.Fatalf("resolved identity=%+v", identity)
	}
}

func TestPayloadBrokerHostStatePublisherWritesEmptySnapshotForNewSession(t *testing.T) {
	store := newTestBindingStore(t)
	old := validTestBinding(DeploymentSystemdService)
	if err := store.Create(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ownerUID := uint32(os.Getuid())
	assignmentPath := filepath.Join(dir, "assignments.json")
	if err := os.WriteFile(assignmentPath, []byte(`{"version":2,"identities":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	publisher, err := NewPayloadBrokerHostStatePublisher(
		store, filepath.Join(dir, "session-id"), filepath.Join(dir, "identities.json"), assignmentPath, ownerUID,
	)
	if err != nil {
		t.Fatal(err)
	}
	result, err := publisher.Publish(context.Background(), "hs_new")
	if err != nil {
		t.Fatal(err)
	}
	if result.PublishedRuntime != 0 {
		t.Fatalf("published stale runtime count=%d", result.PublishedRuntime)
	}
	data, err := os.ReadFile(filepath.Join(dir, "identities.json"))
	if err != nil {
		t.Fatal(err)
	}
	var document payloadBrokerIdentityFile
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	if len(document.Identities) != 0 {
		t.Fatalf("stale identities published: %+v", document.Identities)
	}
	provider, err := NewFilePayloadBrokerIdentityProvider(filepath.Join(dir, "identities.json"), ownerUID, 1200)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.ResolvePayloadBrokerIdentity(context.Background(), old); !errors.Is(err, ErrPayloadBrokerBinding) {
		t.Fatalf("empty snapshot resolution error=%v", err)
	}
}

func TestPayloadBrokerHostStatePublisherRejectsReadyBindingWithoutExactAssignment(t *testing.T) {
	store := newTestBindingStore(t)
	binding := validTestBinding(DeploymentSystemdService)
	binding.HostSessionID = "hs_current"
	if err := store.Create(context.Background(), binding); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	assignmentPath := filepath.Join(dir, "assignments.json")
	if err := os.WriteFile(assignmentPath, []byte(`{"version":2,"identities":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	sessionPath := filepath.Join(dir, "session-id")
	identityPath := filepath.Join(dir, "identities.json")
	publisher, err := NewPayloadBrokerHostStatePublisher(store, sessionPath, identityPath, assignmentPath, uint32(os.Getuid()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publisher.Publish(context.Background(), "hs_current"); !errors.Is(err, ErrPayloadBrokerHostState) {
		t.Fatalf("missing assignment error=%v", err)
	}
	for _, path := range []string{sessionPath, identityPath} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed publication created %s: err=%v", path, err)
		}
	}
}

func TestPayloadBrokerHostStatePublisherReplacesSymlinkEntryWithoutFollowingIt(t *testing.T) {
	store := newTestBindingStore(t)
	dir := t.TempDir()
	ownerUID := uint32(os.Getuid())
	sessionPath := filepath.Join(dir, "session-id")
	identityPath := filepath.Join(dir, "identities.json")
	assignmentPath := filepath.Join(dir, "assignments.json")
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, identityPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(assignmentPath, []byte(`{"version":2,"identities":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	publisher, err := NewPayloadBrokerHostStatePublisher(store, sessionPath, identityPath, assignmentPath, ownerUID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publisher.Publish(context.Background(), "hs_empty"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(identityPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0600 {
		t.Fatalf("identity output was not safely replaced: mode=%v", info.Mode())
	}
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "untouched" {
		t.Fatalf("symlink target changed: data=%q err=%v", data, err)
	}
}

func TestPayloadBrokerHostStatePublisherRejectsDuplicateAndInvalidAssignments(t *testing.T) {
	base := payloadBrokerIdentityRecord{
		InstanceID: "runtime-01", PluginID: "example/plugin", PluginVersion: "1.0.0",
		ArtifactSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		BootstrapUID:   1201, BootstrapGID: 1300, BootstrapSocketGID: 1200, PayloadUID: 1202, PayloadGID: 1202,
	}
	cases := map[string][]payloadBrokerIdentityRecord{
		"duplicate":      {base, base},
		"shared uid":     {func() payloadBrokerIdentityRecord { v := base; v.PayloadUID = v.BootstrapUID; return v }()},
		"invalid digest": {func() payloadBrokerIdentityRecord { v := base; v.ArtifactSHA256 = "not-a-digest"; return v }()},
	}
	for name, records := range cases {
		t.Run(name, func(t *testing.T) {
			data, err := json.Marshal(payloadBrokerAssignmentFile{Version: 2, Identities: records})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := decodePayloadBrokerIdentityAssignments(data); !errors.Is(err, ErrPayloadBrokerHostState) {
				t.Fatalf("invalid assignment error=%v", err)
			}
		})
	}
}

func TestNewPayloadBrokerHostSessionIDIsUniqueAndValid(t *testing.T) {
	first, err := NewPayloadBrokerHostSessionID()
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewPayloadBrokerHostSessionID()
	if err != nil {
		t.Fatal(err)
	}
	if first == second || len(first) != 67 || len(second) != 67 {
		t.Fatalf("session identifiers are not unique/valid: %q %q", first, second)
	}
}

func TestWritePayloadBrokerTrustedFileAtomicUsesNoFollowDirectoryAndMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := writePayloadBrokerTrustedFileAtomic(path, uint32(os.Getuid()), []byte("{}\n")); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		t.Fatal(err)
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Uid != uint32(os.Getuid()) || stat.Nlink != 1 || stat.Mode&0777 != 0600 {
		t.Fatalf("unsafe published file metadata: %+v", stat)
	}
}
