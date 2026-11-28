package discovery

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"pride-plugin-module/capability"
	"pride-plugin-module/domain"
	"pride-plugin-module/registry"
)

func TestEvaluateCapabilityDependenciesDiscoversTransitiveCandidates(t *testing.T) {
	consumer := pluginWithContract("com.example.consumer", "1.0.0", "1.0.0",
		"acme.app/start", domain.PluginStateEnabled)
	consumer.Protected.CapabilityContracts[0].Dependencies = []domain.CapabilityDependency{{
		CapabilityID: "acme.storage/read", VersionRequirement: ">=1.0.0", Kind: "required",
	}}

	storage := pluginWithContract("com.example.storage", "1.0.0", "1.2.0",
		"acme.storage/read", domain.PluginStateEnabled)
	storage.Protected.CapabilityContracts[0].Dependencies = []domain.CapabilityDependency{{
		CapabilityID: "acme.cache/get", VersionRequirement: ">=2.0.0 <3.0.0", Kind: "required",
	}}

	cache := pluginWithContract("com.example.cache", "1.0.0", "2.1.0",
		"acme.cache/get", domain.PluginStateEnabled)
	cache.Protected.CapabilityContracts[0].Dependencies = nil

	service := newTestService(t, consumer, storage, cache)
	result, err := service.EvaluateCapabilityDependencies(context.Background(), CapabilityDependencyQuery{
		RootPluginIDs: []string{"com.example.consumer"},
	})
	if err != nil {
		t.Fatalf("EvaluateCapabilityDependencies() error = %v", err)
	}
	if len(result.Nodes) != 3 {
		t.Fatalf("evaluated node count = %d, want 3", len(result.Nodes))
	}

	byPlugin := make(map[string]capability.DependencyNodeResult, len(result.Nodes))
	for _, node := range result.Nodes {
		byPlugin[node.PluginID] = node
	}
	if byPlugin["com.example.consumer"].Dependencies[0].Status != capability.DependencyStatusResolved {
		t.Fatalf("consumer dependency = %+v", byPlugin["com.example.consumer"].Dependencies)
	}
	if byPlugin["com.example.storage"].Dependencies[0].Status != capability.DependencyStatusResolved {
		t.Fatalf("storage dependency = %+v", byPlugin["com.example.storage"].Dependencies)
	}
	if len(byPlugin["com.example.cache"].Dependencies) != 0 {
		t.Fatalf("cache dependencies = %+v, want none", byPlugin["com.example.cache"].Dependencies)
	}
}

func TestEvaluateCapabilityDependenciesReportsMissingRequiredProvider(t *testing.T) {
	consumer := pluginWithContract("com.example.consumer", "1.0.0", "1.0.0",
		"acme.app/start", domain.PluginStateEnabled)
	consumer.Protected.CapabilityContracts[0].Dependencies = []domain.CapabilityDependency{{
		CapabilityID: "acme.storage/read", VersionRequirement: ">=1.0.0", Kind: "required",
	}}
	service := newTestService(t, consumer)

	result, err := service.EvaluateCapabilityDependencies(context.Background(), CapabilityDependencyQuery{
		RootPluginIDs: []string{"com.example.consumer"},
	})
	if err != nil {
		t.Fatalf("EvaluateCapabilityDependencies() error = %v", err)
	}
	if len(result.Nodes) != 1 || len(result.Nodes[0].Dependencies) != 1 ||
		result.Nodes[0].Dependencies[0].Status != capability.DependencyStatusMissingRequired {
		t.Fatalf("evaluation = %+v", result)
	}
}

func TestEvaluateCapabilityDependenciesIncludesDisabledCandidates(t *testing.T) {
	consumer := pluginWithContract("com.example.consumer", "1.0.0", "1.0.0",
		"acme.app/start", domain.PluginStateEnabled)
	consumer.Protected.CapabilityContracts[0].Dependencies = []domain.CapabilityDependency{{
		CapabilityID: "acme.storage/read", VersionRequirement: ">=1.0.0", Kind: "required",
	}}
	provider := pluginWithContract("com.example.storage", "1.0.0", "1.1.0",
		"acme.storage/read", domain.PluginStateDisabled)
	provider.Available = false
	provider.Protected.CapabilityContracts[0].Dependencies = nil

	service := newTestService(t, consumer, provider)
	result, err := service.EvaluateCapabilityDependencies(context.Background(), CapabilityDependencyQuery{
		RootPluginIDs: []string{"com.example.consumer"},
	})
	if err != nil {
		t.Fatalf("EvaluateCapabilityDependencies() error = %v", err)
	}
	if len(result.Nodes) != 2 || result.Nodes[1].PluginID != "com.example.storage" {
		t.Fatalf("disabled provider should remain in the declaration graph: %+v", result.Nodes)
	}
	if result.Nodes[0].Dependencies[0].Status != capability.DependencyStatusResolved {
		t.Fatalf("dependency = %+v, want resolved declaration candidate", result.Nodes[0].Dependencies[0])
	}
}

func TestEvaluateCapabilityDependenciesEnforcesGraphNodeLimitAcrossPages(t *testing.T) {
	consumer := pluginWithContract("com.example.consumer", "1.0.0", "1.0.0",
		"acme.app/start", domain.PluginStateEnabled)
	consumer.Protected.CapabilityContracts[0].Dependencies = []domain.CapabilityDependency{{
		CapabilityID: "acme.storage/read", VersionRequirement: ">=1.0.0", Kind: "required",
	}}
	plugins := []domain.Plugin{consumer}
	for i := 0; i < capability.MaxDependencyGraphNodes; i++ {
		provider := pluginWithContract(
			fmt.Sprintf("com.example.storage-%03d", i), "1.0.0", "1.0.0",
			"acme.storage/read", domain.PluginStateEnabled,
		)
		provider.Protected.CapabilityContracts[0].Dependencies = nil
		plugins = append(plugins, provider)
	}
	service := newTestService(t, plugins...)

	_, err := service.EvaluateCapabilityDependencies(context.Background(), CapabilityDependencyQuery{
		RootPluginIDs: []string{"com.example.consumer"},
	})
	if !errors.Is(err, capability.ErrDependencyGraphTooLarge) {
		t.Fatalf("error = %v, want ErrDependencyGraphTooLarge", err)
	}
}

func TestEvaluateCapabilityDependenciesRejectsInvalidQueriesAndMetadata(t *testing.T) {
	service := newTestService(t)
	if _, err := service.EvaluateCapabilityDependencies(context.Background(), CapabilityDependencyQuery{}); !errors.Is(err, ErrInvalidDependencyQuery) {
		t.Fatalf("empty roots error = %v", err)
	}
	if _, err := service.EvaluateCapabilityDependencies(context.Background(), CapabilityDependencyQuery{
		RootPluginIDs: []string{"missing", "missing"},
	}); !errors.Is(err, ErrInvalidDependencyQuery) {
		t.Fatalf("duplicate roots error = %v", err)
	}
	if _, err := service.EvaluateCapabilityDependencies(context.Background(), CapabilityDependencyQuery{
		RootPluginIDs: []string{"missing"},
	}); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("missing root error = %v", err)
	}

	invalid := pluginWithContract("com.example.invalid", "1.0.0", "not-semver",
		"acme.text/generate", domain.PluginStateEnabled)
	invalid.Protected.CapabilityContracts[0].Dependencies = nil
	invalidService := newTestService(t, invalid)
	if _, err := invalidService.EvaluateCapabilityDependencies(context.Background(), CapabilityDependencyQuery{
		RootPluginIDs: []string{"com.example.invalid"},
	}); !errors.Is(err, ErrInvalidCapabilityMetadata) {
		t.Fatalf("invalid persisted metadata error = %v", err)
	}
}

func TestEvaluateCapabilityDependenciesRequiresVersionedRootContracts(t *testing.T) {
	service := newTestService(t, discoveryPlugin(
		"com.example.legacy", domain.PluginTypeActive, domain.PluginStateEnabled, "acme.text/generate",
	))
	_, err := service.EvaluateCapabilityDependencies(context.Background(), CapabilityDependencyQuery{
		RootPluginIDs: []string{"com.example.legacy"},
	})
	if !errors.Is(err, ErrNoCapabilityContracts) {
		t.Fatalf("error = %v, want ErrNoCapabilityContracts", err)
	}
}

func TestEvaluateCapabilityDependenciesDelegatesCoreOwnedDependencies(t *testing.T) {
	consumer := pluginWithContract("com.example.consumer", "1.0.0", "1.0.0",
		"acme.app/start", domain.PluginStateEnabled)
	consumer.Protected.CapabilityContracts[0].Dependencies = []domain.CapabilityDependency{{
		CapabilityID: "io.pride/text.generate", VersionRequirement: ">=1.0.0", Kind: "required",
	}}
	service := newTestService(t, consumer)

	result, err := service.EvaluateCapabilityDependencies(context.Background(), CapabilityDependencyQuery{
		RootPluginIDs: []string{"com.example.consumer"},
	})
	if err != nil {
		t.Fatalf("EvaluateCapabilityDependencies() error = %v", err)
	}
	if len(result.Nodes) != 1 || len(result.Nodes[0].Dependencies) != 1 {
		t.Fatalf("evaluation = %+v", result)
	}
	dependency := result.Nodes[0].Dependencies[0]
	if dependency.Status != capability.DependencyStatusPlatformOwned {
		t.Fatalf("dependency status = %v, want platform-owned", dependency.Status)
	}
	if len(dependency.MatchingProviders) != 0 {
		t.Fatalf("Plugin Module must not resolve Core-owned providers: %+v", dependency.MatchingProviders)
	}
}

type mutatingListRepository struct {
	registry.Repository
	listCalls      int
	afterFirstList func()
}

func (r *mutatingListRepository) List(ctx context.Context) ([]domain.Plugin, error) {
	r.listCalls++
	plugins, err := r.Repository.List(ctx)
	if err == nil && r.listCalls == 1 && r.afterFirstList != nil {
		r.afterFirstList()
	}
	return plugins, err
}

func TestEvaluateCapabilityDependenciesUsesOneRegistrySnapshot(t *testing.T) {
	consumer := pluginWithContract("com.example.consumer", "1.0.0", "1.0.0",
		"acme.app/start", domain.PluginStateEnabled)
	consumer.Protected.CapabilityContracts[0].Dependencies = []domain.CapabilityDependency{{
		CapabilityID: "acme.storage/read", VersionRequirement: ">=1.0.0", Kind: "required",
	}}

	storage := pluginWithContract("com.example.storage", "1.0.0", "1.0.0",
		"acme.storage/read", domain.PluginStateEnabled)
	storage.Protected.CapabilityContracts[0].Dependencies = []domain.CapabilityDependency{{
		CapabilityID: "acme.cache/get", VersionRequirement: ">=1.0.0", Kind: "required",
	}}

	base := registry.NewMemoryRepository()
	for _, plugin := range []domain.Plugin{consumer, storage} {
		if err := base.Create(context.Background(), plugin); err != nil {
			t.Fatalf("Create(%q) error = %v", plugin.ID, err)
		}
	}
	repository := &mutatingListRepository{Repository: base}
	repository.afterFirstList = func() {
		cache := pluginWithContract("com.example.cache", "1.0.0", "1.0.0",
			"acme.cache/get", domain.PluginStateEnabled)
		cache.Protected.CapabilityContracts[0].Dependencies = nil
		if err := base.Create(context.Background(), cache); err != nil {
			t.Fatalf("Create(cache) error = %v", err)
		}
	}
	service, err := NewService(repository)
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}

	result, err := service.EvaluateCapabilityDependencies(context.Background(), CapabilityDependencyQuery{
		RootPluginIDs: []string{"com.example.consumer"},
	})
	if err != nil {
		t.Fatalf("EvaluateCapabilityDependencies() error = %v", err)
	}
	if repository.listCalls != 1 {
		t.Fatalf("registry List() calls = %d, want exactly one snapshot read", repository.listCalls)
	}
	if len(result.Nodes) != 2 {
		t.Fatalf("evaluation mixed registry snapshots: got %d nodes, want 2 from initial snapshot: %+v",
			len(result.Nodes), result.Nodes)
	}
	if result.Nodes[0].Dependencies[0].Status != capability.DependencyStatusResolved {
		t.Fatalf("consumer dependency = %+v, want resolved within initial snapshot", result.Nodes[0].Dependencies[0])
	}
	if result.Nodes[1].Dependencies[0].Status != capability.DependencyStatusMissingRequired {
		t.Fatalf("storage dependency = %+v, want missing within initial snapshot", result.Nodes[1].Dependencies[0])
	}
}
