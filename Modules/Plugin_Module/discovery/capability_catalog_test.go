package discovery

import (
	"context"
	"errors"
	"testing"

	"pride-plugin-module/domain"
	"pride-plugin-module/registry"
)

func pluginWithContract(pluginID, pluginVersion, contractVersion, capabilityID string, state domain.PluginState) domain.Plugin {
	plugin := discoveryPlugin(pluginID, domain.PluginTypeActive, state, "")
	plugin.Manifest.Version = pluginVersion
	plugin.Protected.CapabilityContracts = []domain.CapabilityContract{{
		ID:              capabilityID,
		Name:            "Generate text",
		ContractVersion: contractVersion,
		InvocationMode:  "io.pride.invocation/request-response",
		InputSchemaRef:  "schemas/input.json",
		OutputSchemaRef: "schemas/output.json",
		Dependencies: []domain.CapabilityDependency{{
			CapabilityID:       "acme.storage/read",
			VersionRequirement: ">=1.0.0 <2.0.0",
			Kind:               "required",
		}},
	}}
	return plugin
}

func TestFindCapabilityCandidatesReturnsVersionedDeclarations(t *testing.T) {
	service := newTestService(t,
		pluginWithContract("com.example.alpha", "1.0.0", "1.2.0", "acme.text/generate", domain.PluginStateEnabled),
		pluginWithContract("com.example.beta", "2.1.0", "2.0.0", "acme.text/generate", domain.PluginStateDisabled),
		discoveryPlugin("com.example.legacy", domain.PluginTypeActive, domain.PluginStateEnabled, "acme.text/generate"),
		pluginWithContract("com.example.other", "1.0.0", "1.0.0", "acme.text/summarize", domain.PluginStateEnabled),
	)

	page, err := service.FindCapabilityCandidates(context.Background(), CapabilityCandidateQuery{
		CapabilityID:       "acme.text/generate",
		VersionRequirement: ">=1.0.0 <2.0.0",
	})
	if err != nil {
		t.Fatalf("FindCapabilityCandidates() error = %v", err)
	}
	if len(page.Candidates) != 1 {
		t.Fatalf("candidate count = %d, want 1", len(page.Candidates))
	}
	candidate := page.Candidates[0]
	if candidate.PluginID != "com.example.alpha" || candidate.PluginVersion != "1.0.0" ||
		candidate.Contract.ContractVersion != "1.2.0" {
		t.Fatalf("candidate = %+v", candidate)
	}
	if len(candidate.Contract.Dependencies) != 1 ||
		candidate.Contract.Dependencies[0].CapabilityID != "acme.storage/read" {
		t.Fatal("candidate must preserve its declarative dependencies")
	}
}

func TestFindCapabilityCandidatesDoesNotDecideLifecycleEligibility(t *testing.T) {
	plugin := pluginWithContract("com.example.disabled", "1.0.0", "1.0.0", "acme.text/generate", domain.PluginStateDisabled)
	plugin.Available = false
	service := newTestService(t, plugin)

	page, err := service.FindCapabilityCandidates(context.Background(), CapabilityCandidateQuery{
		CapabilityID: "acme.text/generate",
	})
	if err != nil {
		t.Fatalf("FindCapabilityCandidates() error = %v", err)
	}
	if len(page.Candidates) != 1 {
		t.Fatalf("disabled Plugin should remain visible as a declaration candidate, got %d", len(page.Candidates))
	}
}

func TestFindCapabilityCandidatesPaginatesDeterministically(t *testing.T) {
	service := newTestService(t,
		pluginWithContract("com.example.charlie", "1.0.0", "1.0.0", "acme.text/generate", domain.PluginStateEnabled),
		pluginWithContract("com.example.alpha", "1.0.0", "1.0.0", "acme.text/generate", domain.PluginStateEnabled),
		pluginWithContract("com.example.bravo", "1.0.0", "1.0.0", "acme.text/generate", domain.PluginStateEnabled),
	)

	first, err := service.FindCapabilityCandidates(context.Background(), CapabilityCandidateQuery{
		CapabilityID: "acme.text/generate", PageSize: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Candidates) != 2 || first.NextPageToken == "" ||
		first.Candidates[0].PluginID != "com.example.alpha" ||
		first.Candidates[1].PluginID != "com.example.bravo" {
		t.Fatalf("first page = %+v", first)
	}
	second, err := service.FindCapabilityCandidates(context.Background(), CapabilityCandidateQuery{
		CapabilityID: "acme.text/generate", PageSize: 2, PageToken: first.NextPageToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Candidates) != 1 || second.Candidates[0].PluginID != "com.example.charlie" ||
		second.NextPageToken != "" {
		t.Fatalf("second page = %+v", second)
	}
}

func TestFindCapabilityCandidatesRejectsStaleTokenWhenContractChanges(t *testing.T) {
	repositoryPlugin := pluginWithContract("com.example.alpha", "1.0.0", "1.0.0", "acme.text/generate", domain.PluginStateEnabled)
	service := newTestService(t,
		repositoryPlugin,
		pluginWithContract("com.example.bravo", "1.0.0", "1.0.0", "acme.text/generate", domain.PluginStateEnabled),
	)
	first, err := service.FindCapabilityCandidates(context.Background(), CapabilityCandidateQuery{
		CapabilityID: "acme.text/generate", PageSize: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.NextPageToken == "" {
		t.Fatal("expected continuation token")
	}
	repo := service.repository.(*registry.MemoryRepository)
	if err := repo.Create(context.Background(),
		pluginWithContract("com.example.charlie", "1.0.0", "1.0.0", "acme.text/generate", domain.PluginStateEnabled)); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	_, err = service.FindCapabilityCandidates(context.Background(), CapabilityCandidateQuery{
		CapabilityID: "acme.text/generate", PageSize: 1, PageToken: first.NextPageToken,
	})
	if !errors.Is(err, ErrInvalidPageToken) {
		t.Fatalf("stale page token error = %v, want ErrInvalidPageToken", err)
	}
}

func TestFindCapabilityCandidatesRejectsInvalidQueriesAndPersistedVersions(t *testing.T) {
	service := newTestService(t,
		pluginWithContract("com.example.alpha", "1.0.0", "not-semver", "acme.text/generate", domain.PluginStateEnabled),
	)
	if _, err := service.FindCapabilityCandidates(context.Background(), CapabilityCandidateQuery{CapabilityID: "Bad/ID"}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("invalid ID error = %v", err)
	}
	if _, err := service.FindCapabilityCandidates(context.Background(), CapabilityCandidateQuery{
		CapabilityID: "acme.text/generate", VersionRequirement: "^1.0.0",
	}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("invalid version requirement error = %v", err)
	}
	if _, err := service.FindCapabilityCandidates(context.Background(), CapabilityCandidateQuery{
		CapabilityID: "acme.text/generate",
	}); !errors.Is(err, ErrInvalidCapabilityMetadata) {
		t.Fatalf("invalid persisted version error = %v", err)
	}
}

func TestFindCapabilityCandidatesRejectsDuplicateDeclaration(t *testing.T) {
	plugin := pluginWithContract("com.example.alpha", "1.0.0", "1.0.0", "acme.text/generate", domain.PluginStateEnabled)
	plugin.Protected.CapabilityContracts = append(plugin.Protected.CapabilityContracts, plugin.Protected.CapabilityContracts[0])
	service := newTestService(t, plugin)
	if _, err := service.FindCapabilityCandidates(context.Background(), CapabilityCandidateQuery{
		CapabilityID: "acme.text/generate",
	}); !errors.Is(err, ErrInvalidCapabilityMetadata) {
		t.Fatalf("duplicate declaration error = %v", err)
	}
}
