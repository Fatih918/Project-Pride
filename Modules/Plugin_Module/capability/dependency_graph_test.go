package capability

import "testing"

func dependencyDeclaration(id, version string, dependencies ...CapabilityDependency) CapabilityDeclaration {
	return CapabilityDeclaration{
		ID: id, Name: id, ContractVersion: version,
		InvocationMode:  "io.pride.invocation/request-response",
		InputSchemaRef:  "schemas/input.json",
		OutputSchemaRef: "schemas/output.json",
		Dependencies:    dependencies,
	}
}

func dependencyNode(pluginID string, declaration CapabilityDeclaration) DependencyNode {
	return DependencyNode{PluginID: pluginID, Declaration: declaration}
}

func TestEvaluateDependenciesMatchesAllCompatibleProviders(t *testing.T) {
	nodes := []DependencyNode{
		dependencyNode("plugin.consumer", dependencyDeclaration("acme.text/generate", "1.0.0",
			CapabilityDependency{CapabilityID: "acme.storage/read", VersionRequirement: ">=1.0.0 <2.0.0", Kind: "required"})),
		dependencyNode("plugin.storage-a", dependencyDeclaration("acme.storage/read", "1.4.0")),
		dependencyNode("plugin.storage-b", dependencyDeclaration("acme.storage/read", "1.9.0")),
		dependencyNode("plugin.storage-old", dependencyDeclaration("acme.storage/read", "2.0.0")),
	}
	result, err := EvaluateDependencies(nodes)
	if err != nil {
		t.Fatalf("EvaluateDependencies() error = %v", err)
	}
	consumer := result.Nodes[0]
	if consumer.PluginID != "plugin.consumer" || len(consumer.Dependencies) != 1 {
		t.Fatalf("consumer result = %+v", consumer)
	}
	dependency := consumer.Dependencies[0]
	if dependency.Status != DependencyStatusResolved || len(dependency.MatchingProviders) != 2 {
		t.Fatalf("dependency result = %+v", dependency)
	}
	if dependency.MatchingProviders[0].PluginID != "plugin.storage-a" ||
		dependency.MatchingProviders[1].PluginID != "plugin.storage-b" {
		t.Fatalf("matching providers are not deterministic: %+v", dependency.MatchingProviders)
	}
}

func TestEvaluateDependenciesDistinguishesMissingRequiredAndOptional(t *testing.T) {
	result, err := EvaluateDependencies([]DependencyNode{
		dependencyNode("plugin.consumer", dependencyDeclaration("acme.text/generate", "1.0.0",
			CapabilityDependency{CapabilityID: "acme.storage/read", VersionRequirement: ">=1.0.0", Kind: "required"},
			CapabilityDependency{CapabilityID: "acme.cache/read", VersionRequirement: ">=1.0.0", Kind: "optional"})),
	})
	if err != nil {
		t.Fatalf("EvaluateDependencies() error = %v", err)
	}
	dependencies := result.Nodes[0].Dependencies
	if dependencies[0].Status != DependencyStatusMissingRequired ||
		dependencies[1].Status != DependencyStatusMissingOptional {
		t.Fatalf("dependency statuses = %+v", dependencies)
	}
}

func TestEvaluateDependenciesReportsPotentialRequiredCycle(t *testing.T) {
	result, err := EvaluateDependencies([]DependencyNode{
		dependencyNode("plugin.text", dependencyDeclaration("acme.text/generate", "1.0.0",
			CapabilityDependency{CapabilityID: "acme.storage/read", VersionRequirement: ">=1.0.0", Kind: "required"})),
		dependencyNode("plugin.storage", dependencyDeclaration("acme.storage/read", "1.0.0",
			CapabilityDependency{CapabilityID: "acme.text/generate", VersionRequirement: ">=1.0.0", Kind: "required"})),
	})
	if err != nil {
		t.Fatalf("EvaluateDependencies() error = %v", err)
	}
	if len(result.PotentialCycles) != 1 || len(result.PotentialCycles[0]) != 2 {
		t.Fatalf("potential cycles = %+v", result.PotentialCycles)
	}
}

func TestEvaluateDependenciesDoesNotTreatOptionalEdgesAsRequiredCycles(t *testing.T) {
	result, err := EvaluateDependencies([]DependencyNode{
		dependencyNode("plugin.text", dependencyDeclaration("acme.text/generate", "1.0.0",
			CapabilityDependency{CapabilityID: "acme.storage/read", VersionRequirement: ">=1.0.0", Kind: "optional"})),
		dependencyNode("plugin.storage", dependencyDeclaration("acme.storage/read", "1.0.0",
			CapabilityDependency{CapabilityID: "acme.text/generate", VersionRequirement: ">=1.0.0", Kind: "optional"})),
	})
	if err != nil {
		t.Fatalf("EvaluateDependencies() error = %v", err)
	}
	if len(result.PotentialCycles) != 0 {
		t.Fatalf("optional-only relationships must not produce required cycles: %+v", result.PotentialCycles)
	}
}

func TestEvaluateDependenciesRejectsInvalidInput(t *testing.T) {
	_, err := EvaluateDependencies([]DependencyNode{
		dependencyNode("plugin.consumer", dependencyDeclaration("acme.text/generate", "invalid")),
	})
	if err == nil {
		t.Fatal("expected invalid contract version to fail")
	}
}

func TestEvaluateDependenciesEnforcesNodeLimit(t *testing.T) {
	nodes := make([]DependencyNode, MaxDependencyGraphNodes+1)
	for i := range nodes {
		nodes[i] = dependencyNode("plugin.example", dependencyDeclaration("acme.text/generate", "1.0.0"))
	}
	if _, err := EvaluateDependencies(nodes); err != ErrDependencyGraphTooLarge {
		t.Fatalf("error = %v, want ErrDependencyGraphTooLarge", err)
	}
}


func TestEvaluateDependenciesDelegatesPlatformOwnedDependenciesToCore(t *testing.T) {
	result, err := EvaluateDependencies([]DependencyNode{
		dependencyNode("plugin.consumer", dependencyDeclaration("acme.app/start", "1.0.0",
			CapabilityDependency{CapabilityID: "io.pride/text.generate", VersionRequirement: ">=1.0.0", Kind: "required"},
		)),
	})
	if err != nil {
		t.Fatalf("EvaluateDependencies() error = %v", err)
	}
	dependency := result.Nodes[0].Dependencies[0]
	if dependency.Status != DependencyStatusPlatformOwned {
		t.Fatalf("dependency status = %v, want platform-owned", dependency.Status)
	}
	if len(dependency.MatchingProviders) != 0 {
		t.Fatalf("Core-owned dependency must not expose Plugin candidates: %+v", dependency.MatchingProviders)
	}
	if len(result.PotentialCycles) != 0 {
		t.Fatalf("Core-owned dependency must not create Plugin graph edges: %+v", result.PotentialCycles)
	}
}
