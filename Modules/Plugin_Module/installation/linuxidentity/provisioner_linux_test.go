//go:build linux

package linuxidentity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeAccount struct {
	uid, gid    uint32
	home, shell string
	groups      []string
}

type fakeCommandRunner struct {
	groups       map[string]uint32
	groupMembers map[string][]string
	users        map[string]fakeAccount
	nextUID      uint32
	nextGID      uint32
	calls        map[string]int
}

func newFakeCommandRunner() *fakeCommandRunner {
	return &fakeCommandRunner{
		groups: make(map[string]uint32), groupMembers: make(map[string][]string), users: make(map[string]fakeAccount),
		nextUID: 2000, nextGID: 3000, calls: make(map[string]int),
	}
}

func (f *fakeCommandRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	key := name + " " + strings.Join(args, " ")
	f.calls[key]++
	switch name {
	case "getent":
		if len(args) != 4 || args[0] != "-s" || args[1] != "files" {
			return nil, errors.New("bad getent args")
		}
		switch args[2] {
		case "group":
			gid, ok := f.groups[args[3]]
			if !ok {
				return nil, errors.New("group not found")
			}
			return []byte(fmt.Sprintf("%s:x:%d:%s\n", args[3], gid, strings.Join(f.groupMembers[args[3]], ","))), nil
		case "passwd":
			user, ok := f.users[args[3]]
			if !ok {
				return nil, errors.New("user not found")
			}
			return []byte(fmt.Sprintf("%s:x:%d:%d::%s:%s\n", args[3], user.uid, user.gid, user.home, user.shell)), nil
		}
	case "groupadd":
		if len(args) != 2 {
			return nil, errors.New("bad groupadd args")
		}
		f.groups[args[1]] = f.nextGID
		f.groupMembers[args[1]] = nil
		f.nextGID++
		return nil, nil
	case "useradd":
		if len(args) < 2 {
			return nil, errors.New("bad useradd args")
		}
		username := args[len(args)-1]
		gid := f.nextGID
		f.nextGID++
		uid := f.nextUID
		f.nextUID++
		groups := []string{username}
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "--groups" && i+1 < len(args)-1 {
				groups = append(groups, strings.Split(args[i+1], ",")...)
			}
		}
		f.groups[username] = gid
		f.groupMembers[username] = nil
		for _, group := range groups[1:] {
			f.groupMembers[group] = append(f.groupMembers[group], username)
		}
		f.users[username] = fakeAccount{uid: uid, gid: gid, home: defaultHome, shell: defaultNoLoginShell, groups: groups}
		return nil, nil
	case "id":
		if len(args) != 2 || args[0] != "-nG" {
			return nil, errors.New("bad id args")
		}
		user, ok := f.users[args[1]]
		if !ok {
			return nil, errors.New("user not found")
		}
		return []byte(strings.Join(user.groups, " ") + "\n"), nil
	case "gpasswd":
		if len(args) != 3 || args[0] != "-d" {
			return nil, errors.New("bad gpasswd args")
		}
		username, group := args[1], args[2]
		members := f.groupMembers[group]
		filtered := members[:0]
		for _, member := range members {
			if member != username {
				filtered = append(filtered, member)
			}
		}
		f.groupMembers[group] = filtered
		user, ok := f.users[username]
		if !ok {
			return nil, errors.New("user not found")
		}
		groups := user.groups[:0]
		for _, memberGroup := range user.groups {
			if memberGroup != group {
				groups = append(groups, memberGroup)
			}
		}
		user.groups = groups
		f.users[username] = user
		return []byte("removed"), nil
	}
	return nil, fmt.Errorf("unexpected command: %s", key)
}

func validRuntimeIdentities() []RuntimeIdentity {
	return []RuntimeIdentity{
		{InstanceID: "runtime-one", PluginID: "com.example.one", PluginVersion: "1.2.3", ArtifactSHA256: strings.Repeat("a", 64)},
		{InstanceID: "runtime-two", PluginID: "com.example.two", PluginVersion: "2.0.0", ArtifactSHA256: strings.Repeat("b", 64)},
	}
}

func TestProvisionerCreatesDistinctBootstrapAndPayloadAccounts(t *testing.T) {
	runner := newFakeCommandRunner()
	var writtenPath string
	var written []byte
	provisioner, err := NewProvisioner(runner, "/etc/pride/payload-broker-identity-assignments.json")
	if err != nil {
		t.Fatal(err)
	}
	provisioner.writeAssignment = func(path string, data []byte) error {
		writtenPath = path
		written = append([]byte(nil), data...)
		return nil
	}

	identities, err := provisioner.Provision(context.Background(), validRuntimeIdentities())
	if err != nil {
		t.Fatal(err)
	}
	if len(identities) != 2 {
		t.Fatalf("identities=%d, want 2", len(identities))
	}
	if identities[0].BootstrapUID == identities[0].PayloadUID ||
		identities[0].BootstrapUID == identities[1].BootstrapUID ||
		identities[0].PayloadUID == identities[1].PayloadUID {
		t.Fatalf("UIDs are not isolated: %+v", identities)
	}
	if identities[0].BootstrapGID == identities[1].BootstrapGID || identities[0].BootstrapGID == 0 ||
		identities[0].BootstrapSocketGID != identities[1].BootstrapSocketGID || identities[0].BootstrapSocketGID == 0 {
		t.Fatalf("Bootstrap primary GIDs are not isolated or socket GIDs differ: %+v", identities)
	}
	if writtenPath != "/etc/pride/payload-broker-identity-assignments.json" {
		t.Fatalf("assignment path=%q", writtenPath)
	}
	var document assignmentDocument
	if err := json.Unmarshal(written, &document); err != nil {
		t.Fatal(err)
	}
	if document.Version != 2 || len(document.Identities) != 2 ||
		document.Identities[0].BootstrapUID != identities[0].BootstrapUID ||
		document.Identities[1].PayloadUID != identities[1].PayloadUID {
		t.Fatalf("assignment document=%+v", document)
	}
	for _, user := range runner.users {
		if user.home != defaultHome || user.shell != defaultNoLoginShell {
			t.Fatalf("account is not locked to non-login profile: %+v", user)
		}
	}
}

func TestProvisionerIsIdempotentForExistingAccounts(t *testing.T) {
	runner := newFakeCommandRunner()
	provisioner, _ := NewProvisioner(runner, "/etc/pride/assignments.json")
	provisioner.writeAssignment = func(string, []byte) error { return nil }
	first, err := provisioner.Provision(context.Background(), validRuntimeIdentities())
	if err != nil {
		t.Fatal(err)
	}
	second, err := provisioner.Provision(context.Background(), validRuntimeIdentities())
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != len(second) {
		t.Fatalf("first/second=%d/%d", len(first), len(second))
	}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("identity %d changed: %+v != %+v", i, first[i], second[i])
		}
	}
	for command, count := range runner.calls {
		if strings.HasPrefix(command, "useradd ") && count != 1 {
			t.Fatalf("%s called %d times, want once", command, count)
		}
	}
}

func TestProvisionerRejectsInvalidOrDuplicateRuntimeIdentity(t *testing.T) {
	cases := map[string][]RuntimeIdentity{
		"duplicate instance": {validRuntimeIdentities()[0], validRuntimeIdentities()[0]},
		"invalid digest":     {{InstanceID: "runtime", PluginID: "plugin", PluginVersion: "1.0.0", ArtifactSHA256: "not-a-digest"}},
		"missing plugin":     {{InstanceID: "runtime", PluginVersion: "1.0.0", ArtifactSHA256: strings.Repeat("a", 64)}},
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			runner := newFakeCommandRunner()
			provisioner, _ := NewProvisioner(runner, "/etc/pride/assignments.json")
			if _, err := provisioner.Provision(context.Background(), input); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("Provision() error=%v, want invalid input", err)
			}
			if len(runner.users) != 0 || len(runner.groups) != 0 {
				t.Fatalf("invalid input caused account changes: users=%v groups=%v", runner.users, runner.groups)
			}
		})
	}
}

func TestProvisionerRejectsExistingInteractiveAccount(t *testing.T) {
	runner := newFakeCommandRunner()
	runner.groups[defaultBootstrapGroup] = 1500
	runner.groupMembers[defaultBootstrapGroup] = nil
	bootstrapName, _ := accountNames("runtime-one")
	runner.users[bootstrapName] = fakeAccount{uid: 1800, gid: 1801, home: "/home/user", shell: "/bin/bash", groups: []string{defaultBootstrapGroup}}
	provisioner, _ := NewProvisioner(runner, "/etc/pride/assignments.json")
	provisioner.writeAssignment = func(string, []byte) error { return nil }

	if _, err := provisioner.Provision(context.Background(), validRuntimeIdentities()); !errors.Is(err, ErrProvisioning) {
		t.Fatalf("Provision() error=%v, want unsafe existing account rejection", err)
	}
	if _, exists := runner.users[bootstrapName]; !exists {
		t.Fatal("existing account unexpectedly removed")
	}
}

func TestProvisionerDoesNotPublishAssignmentsWhenAccountProvisioningFails(t *testing.T) {
	runner := newFakeCommandRunner()
	provisioner, _ := NewProvisioner(runner, "/etc/pride/assignments.json")
	writes := 0
	provisioner.writeAssignment = func(string, []byte) error { writes++; return nil }
	runner.nextUID = 0

	if _, err := provisioner.Provision(context.Background(), validRuntimeIdentities()); !errors.Is(err, ErrProvisioning) {
		t.Fatalf("Provision() error=%v, want account provisioning failure", err)
	}
	if writes != 0 {
		t.Fatalf("assignment writes=%d, want 0", writes)
	}
}

func TestWriteRootOwnedAssignmentFileUsesAtomicRootOnlyPermissions(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root to verify installer-owned file metadata")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "assignments.json")
	expected := "{\"version\":1,\"identities\":[]}\n"
	if err := writeRootOwnedAssignmentFile(path, []byte(expected)); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("assignment file mode=%#o, want 0600", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != expected {
		t.Fatalf("assignment data=%q err=%v", data, err)
	}
}

func TestProvisionerRejectsUnexpectedSupplementaryGroups(t *testing.T) {
	cases := []struct {
		name             string
		account          string
		group            string
		addToSocketGroup bool
	}{
		{name: "bootstrap extra privileged group", account: "bootstrap", group: "wheel"},
		{name: "payload extra group", account: "payload", group: "video"},
		{name: "payload socket group membership", account: "payload", group: defaultBootstrapGroup, addToSocketGroup: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			runner := newFakeCommandRunner()
			provisioner, _ := NewProvisioner(runner, "/etc/pride/assignments.json")
			writes := 0
			provisioner.writeAssignment = func(string, []byte) error { writes++; return nil }
			if _, err := provisioner.Provision(context.Background(), validRuntimeIdentities()); err != nil {
				t.Fatal(err)
			}

			bootstrapName, payloadName := accountNames("runtime-one")
			username := bootstrapName
			if testCase.account == "payload" {
				username = payloadName
			}
			user := runner.users[username]
			user.groups = append(user.groups, testCase.group)
			runner.users[username] = user
			if testCase.addToSocketGroup {
				runner.groupMembers[defaultBootstrapGroup] = append(runner.groupMembers[defaultBootstrapGroup], username)
			}

			if _, err := provisioner.Provision(context.Background(), validRuntimeIdentities()); !errors.Is(err, ErrProvisioning) {
				t.Fatalf("Provision() error=%v, want unexpected supplementary group rejection", err)
			}
			if writes != 1 {
				t.Fatalf("assignment writes=%d, want only the initial successful publication", writes)
			}
		})
	}
}

func TestProvisionerRejectsUnexpectedSocketGroupMembers(t *testing.T) {
	runner := newFakeCommandRunner()
	runner.groups[defaultBootstrapGroup] = 1500
	runner.groupMembers[defaultBootstrapGroup] = []string{"unrelated-user"}
	provisioner, _ := NewProvisioner(runner, "/etc/pride/assignments.json")
	provisioner.writeAssignment = func(string, []byte) error { return nil }

	if _, err := provisioner.Provision(context.Background(), validRuntimeIdentities()); !errors.Is(err, ErrProvisioning) {
		t.Fatalf("Provision() error=%v, want unexpected socket group member rejection", err)
	}
	if len(runner.users) != 0 {
		t.Fatalf("users created despite unsafe shared group membership: %+v", runner.users)
	}
}

func TestProvisionerExposesResolvedBootstrapGroupForEmptyInventory(t *testing.T) {
	runner := newFakeCommandRunner()
	provisioner, _ := NewProvisioner(runner, "/etc/pride/assignments.json")
	provisioner.writeAssignment = func(string, []byte) error { return nil }

	identities, err := provisioner.Provision(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(identities) != 0 {
		t.Fatalf("identities=%d, want empty inventory", len(identities))
	}
	gid, err := provisioner.BootstrapGroupGID()
	if err != nil || gid == 0 {
		t.Fatalf("BootstrapGroupGID()=(%d,%v), want resolved nonzero GID", gid, err)
	}
}

func TestProvisionerRevokesStaleBootstrapSocketMembershipWithoutDeletingAccounts(t *testing.T) {
	runner := newFakeCommandRunner()
	provisioner, _ := NewProvisioner(runner, "/etc/pride/assignments.json")
	provisioner.writeAssignment = func(string, []byte) error { return nil }

	if _, err := provisioner.Provision(context.Background(), validRuntimeIdentities()); err != nil {
		t.Fatal(err)
	}
	if got := len(runner.groupMembers[defaultBootstrapGroup]); got != 2 {
		t.Fatalf("initial Bootstrap socket group members=%d, want 2", got)
	}

	identities, err := provisioner.Provision(context.Background(), nil)
	if err != nil {
		t.Fatalf("reconcile empty verified runtime inventory: %v", err)
	}
	if len(identities) != 0 {
		t.Fatalf("identities=%d, want 0", len(identities))
	}
	if got := len(runner.groupMembers[defaultBootstrapGroup]); got != 0 {
		t.Fatalf("stale Bootstrap socket group members=%d, want 0", got)
	}
	if got := len(runner.users); got != 4 {
		t.Fatalf("account count=%d, want 4 retained accounts", got)
	}
	for name, user := range runner.users {
		if strings.HasPrefix(name, "pride-b-") && len(user.groups) != 1 {
			t.Fatalf("stale Bootstrap account %q still has supplementary groups: %v", name, user.groups)
		}
	}
}

func TestProvisionerRejectsMalformedStaleBootstrapAccountBeforeRevocation(t *testing.T) {
	runner := newFakeCommandRunner()
	provisioner, _ := NewProvisioner(runner, "/etc/pride/assignments.json")
	provisioner.writeAssignment = func(string, []byte) error { return nil }
	if _, err := provisioner.Provision(context.Background(), validRuntimeIdentities()); err != nil {
		t.Fatal(err)
	}
	bootstrapName, _ := accountNames("runtime-one")
	user := runner.users[bootstrapName]
	user.shell = "/bin/bash"
	runner.users[bootstrapName] = user

	if _, err := provisioner.Provision(context.Background(), nil); !errors.Is(err, ErrProvisioning) {
		t.Fatalf("Provision() error=%v, want unsafe stale account rejection", err)
	}
	if len(runner.groupMembers[defaultBootstrapGroup]) != 2 {
		t.Fatal("unsafe stale account membership was modified")
	}
}
