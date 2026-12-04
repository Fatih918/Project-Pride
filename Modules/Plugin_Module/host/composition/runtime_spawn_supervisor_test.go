package composition

import (
	"context"
	"testing"

	"pride-plugin-module/host/runtimeattachment"
	"pride-plugin-module/runtimeprocess"
)

func TestMarkSupervisorProcessSpawnedRejectsMissingSupervisorOwnership(t *testing.T) {
	repository := &spawnTestRepository{record: validPreparingAttachment()}
	coordinator, err := NewRuntimeSpawnCoordinator(repository, spawnTestIdentityPort{locator: validSpawnLocator()})
	if err != nil {
		t.Fatal(err)
	}
	supervisor := runtimeprocess.NewSupervisor()
	_, err = coordinator.MarkSupervisorProcessSpawned(
		context.Background(),
		repository.record.Identity,
		1,
		"launch-1",
		supervisor,
		nil,
		repository.record.Identity.ArtifactSHA256,
	)
	if err == nil {
		t.Fatal("MarkSupervisorProcessSpawned() accepted a missing process handle")
	}
	if repository.record.State != runtimeattachment.StatePreparing || repository.record.Revision != 1 {
		t.Fatal("attachment changed after missing process handle")
	}
}

func TestSupervisorOwnershipRejectsUnregisteredProcess(t *testing.T) {
	supervisor := runtimeprocess.NewSupervisor()
	if supervisor.OwnsProcess(nil, runtimeprocessIdentityForTest(), "launch-1") {
		t.Fatal("OwnsProcess() accepted a nil process")
	}
}

package composition

import (
	"pride-plugin-module/domain"
	"pride-plugin-module/lifecycle"
)

func runtimeprocessIdentityForTest() lifecycle.RuntimeIdentity {
	return lifecycle.RuntimeIdentity{
		InstanceID: "instance-1",
		Artifact: lifecycle.RuntimeArtifact{
			PluginID: domain.PluginID("plugin-1"),
			PluginVersion: "1.0.0",
			SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
	}
}
