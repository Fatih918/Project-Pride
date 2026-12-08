//go:build linux

package linux

import (
	"context"
	"testing"
	"time"
)

func TestSQLiteCgroupBindingListerReturnsOnlyLatestGenerationPerInstance(t *testing.T) {
	store := newTestBindingStore(t)
	first := validTestBinding(DeploymentSystemdService)
	if err := store.Create(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	if err := store.Revoke(context.Background(), first.Identity.InstanceID, first.Generation, first.Revision); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkRemoved(context.Background(), first.Identity.InstanceID, first.Generation, first.Revision+1); err != nil {
		t.Fatal(err)
	}
	second := first
	second.Generation = 2
	second.Revision = 1
	second.State = CgroupBindingReady
	second.Removed = false
	second.RelativePath = "system.slice/pride-host.service/runtime-generation-2/bootstrap"
	second.CreatedAt = first.CreatedAt.Add(time.Minute)
	second.UpdatedAt = second.CreatedAt
	if err := store.Create(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	third := validTestBinding(DeploymentDesktop)
	third.Identity.InstanceID = "runtime-02"
	third.HostSessionID = "host-session-02"
	third.RelativePath = "desktop/runtime-02/bootstrap"
	if err := store.Create(context.Background(), third); err != nil {
		t.Fatal(err)
	}
	got, err := store.ListLatest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("latest bindings count=%d want 2: %+v", len(got), got)
	}
	if got[0].Identity.InstanceID != "runtime-01" || got[0].Generation != 2 ||
		got[1].Identity.InstanceID != "runtime-02" || got[1].Generation != 1 {
		t.Fatalf("unexpected latest bindings: %+v", got)
	}
}

func TestSQLiteCgroupBindingListerRejectsNilContext(t *testing.T) {
	store := newTestBindingStore(t)
	if _, err := store.ListLatest(nil); err == nil {
		t.Fatal("nil context accepted")
	}
}
