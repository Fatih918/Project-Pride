package composition

import (
	"context"

	"pride-plugin-module/domain"
	"pride-plugin-module/host/runtimeattachment"
	"pride-plugin-module/lifecycle"
	"pride-plugin-module/runtimeprocess"
)

// MarkSupervisorProcessSpawned binds the durable SPAWNED transition to the
// exact process object still owned by the Host supervisor. A PID by itself is
// never accepted as proof of supervisor ownership.
func (c *RuntimeSpawnCoordinator) MarkSupervisorProcessSpawned(
	ctx context.Context,
	identity runtimeattachment.RuntimeIdentity,
	attachmentGeneration int64,
	launchOperationID string,
	supervisor *runtimeprocess.Supervisor,
	process *runtimeprocess.Process,
	expectedExecutableSHA256 string,
) (runtimeattachment.Record, error) {
	if supervisor == nil || process == nil {
		return runtimeattachment.Record{}, runtimeattachment.ErrInvalidRecord
	}
	lifecycleIdentity := lifecycle.RuntimeIdentity{
		InstanceID: identity.InstanceID,
		Artifact: lifecycle.RuntimeArtifact{
			PluginID:      domain.PluginID(identity.PluginID),
			PluginVersion: identity.PluginVersion,
			SHA256:        identity.ArtifactSHA256,
		},
	}
	if lifecycleIdentity.Validate() != nil ||
		!supervisor.OwnsProcess(process, lifecycleIdentity, launchOperationID) {
		return runtimeattachment.Record{}, runtimeattachment.ErrInvalidRecord
	}
	pid := process.PID()
	if pid <= 0 {
		return runtimeattachment.Record{}, runtimeattachment.ErrInvalidRecord
	}
	return c.MarkSpawned(
		ctx,
		identity,
		attachmentGeneration,
		launchOperationID,
		runtimeattachment.NewPIDProcessHandle(int64(pid)),
		expectedExecutableSHA256,
	)
}
