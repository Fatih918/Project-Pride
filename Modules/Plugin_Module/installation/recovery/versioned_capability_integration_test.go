package recovery

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pride-plugin-module/domain"
	"pride-plugin-module/installation"
)

func TestRecoveryIntegrationPersistsVersionedCapabilityContracts(t *testing.T) {
	env := newRecoveryIntegrationEnvironment(t)
	ctx := context.Background()

	stagingPath, stagingAbsolute, manifestJSON := createIntegrationPackage(t, env, "integration-capability-v2")
	now := time.Now().UTC().Truncate(time.Nanosecond)
	op := integrationOperation("integration-capability-v2", stagingPath, now)
	descriptor := []byte(`{"$schema":"urn:pride:registry-artifact-descriptor:2","schema_version":"2.0.0","platform_metadata":{"schema_version":"2.0.0"}}`)
	if err := env.repo.BeginOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	if err := env.repo.RecordStaged(ctx, op.OperationID, installation.StagedArtifact{
		StagingPath: stagingPath, DescriptorJSON: descriptor,
	}); err != nil {
		t.Fatal(err)
	}

	finalRelative := "installed/sample.plugin/1.0.0"
	finalAbsolute := filepath.Join(env.layout.PluginStorageRoot(), filepath.FromSlash(finalRelative))
	if err := os.MkdirAll(filepath.Dir(finalAbsolute), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(stagingAbsolute, finalAbsolute); err != nil {
		t.Fatal(err)
	}

	contract := domain.CapabilityContract{
		ID:              "com.example/text.generate",
		Name:            "Text Generation",
		Description:     "Generate text from a prompt",
		ContractVersion: "1.4.2",
		InvocationMode:  "io.pride.invocation/request-response",
		InputSchemaRef:  "schemas/text-input.schema.json",
		OutputSchemaRef: "schemas/text-output.schema.json",
		Dependencies: []domain.CapabilityDependency{{
			CapabilityID:       "io.pride/text.generate",
			VersionRequirement: ">=1.0.0 <2.0.0",
			Kind:               "required",
		}},
	}
	verified := installation.VerifiedArtifact{
		FinalArtifactPath:  finalRelative,
		DigestAlgorithm:    "sha-256",
		DigestValue:        "integration-capability-v2-digest",
		VerificationPolicy: "descriptor-v2.0.0",
		ManifestJSON:       string(manifestJSON),
	}
	if err := env.repo.RecordVerified(ctx, op.OperationID, verified); err != nil {
		t.Fatal(err)
	}
	if err := env.repo.RecordPromoted(ctx, op.OperationID, finalRelative); err != nil {
		t.Fatal(err)
	}

	coordinator, err := New(env.repo, env.repo, env.storage, env.inspect,
		integrationArtifactVerifier{
			finalPath: finalRelative,
			digest:    verified.DigestValue,
			policy:    verified.VerificationPolicy,
			metadata: installation.PlatformMetadata{
				Type: domain.PluginTypePassive,
				Protected: domain.ProtectedMetadata{
					Capabilities:        []domain.Capability{},
					CapabilityContracts: []domain.CapabilityContract{contract},
					PermissionIDs:       []string{"content.read"},
					CompatibilityStatus: "verified",
				},
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	if err := coordinator.Recover(ctx); err != nil {
		t.Fatal(err)
	}

	persisted, err := env.repo.GetOperation(ctx, op.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Phase != installation.PhaseCommitted {
		t.Fatalf("operation phase = %s, want COMMITTED", persisted.Phase)
	}
	plugin, err := env.repo.Get(ctx, op.PluginID)
	if err != nil {
		t.Fatal(err)
	}
	if len(plugin.Protected.CapabilityContracts) != 1 {
		t.Fatalf("persisted capability contract count = %d, want 1", len(plugin.Protected.CapabilityContracts))
	}
	got := plugin.Protected.CapabilityContracts[0]
	if got.ID != contract.ID ||
		got.ContractVersion != contract.ContractVersion ||
		got.InvocationMode != contract.InvocationMode ||
		got.InputSchemaRef != contract.InputSchemaRef ||
		got.OutputSchemaRef != contract.OutputSchemaRef {
		t.Fatalf("versioned capability contract changed across recovery: %#v", got)
	}
	if len(got.Dependencies) != 1 || got.Dependencies[0] != contract.Dependencies[0] {
		t.Fatalf("capability dependencies changed across recovery: %#v", got.Dependencies)
	}
	if len(plugin.Protected.Capabilities) != 0 {
		t.Fatalf("v2 contracts were projected into legacy capabilities: %#v", plugin.Protected.Capabilities)
	}
	if len(plugin.Protected.PermissionIDs) != 1 || plugin.Protected.PermissionIDs[0] != "content.read" {
		t.Fatalf("permission metadata changed across recovery: %#v", plugin.Protected.PermissionIDs)
	}
}
