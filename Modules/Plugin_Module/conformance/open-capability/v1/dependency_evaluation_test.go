package conformance_test

import (
	"reflect"
	"testing"

	"pride-plugin-module/capability"
)

func TestDependencyEvaluationConformance(t *testing.T) {
	nodes := []capability.DependencyNode{
		{
			PluginID: "com.example.consumer",
			Declaration: conformanceDeclaration("acme.app/run", "1.0.0",
				capability.CapabilityDependency{
					CapabilityID: "acme.storage/read", VersionRequirement: ">=1.0.0 <2.0.0", Kind: "required",
				},
				capability.CapabilityDependency{
					CapabilityID: "acme.metrics/publish", VersionRequirement: ">=1.0.0", Kind: "optional",
				},
			),
		},
		{
			PluginID:    "com.example.storage-a",
			Declaration: conformanceDeclaration("acme.storage/read", "1.0.0"),
		},
		{
			PluginID:    "com.example.storage-b",
			Declaration: conformanceDeclaration("acme.storage/read", "1.5.0"),
		},
		{
			PluginID:    "com.example.storage-c",
			Declaration: conformanceDeclaration("acme.storage/read", "2.0.0"),
		},
	}

	evaluation, err := capability.EvaluateDependencies(nodes)
	if err != nil {
		t.Fatalf("EvaluateDependencies() error = %v", err)
	}
	if len(evaluation.Nodes) != 4 {
		t.Fatalf("node count = %d, want 4", len(evaluation.Nodes))
	}
	root := evaluation.Nodes[0]
	if root.PluginID != "com.example.consumer" {
		t.Fatalf("first node = %q, want sorted root Plugin", root.PluginID)
	}
	if len(root.Dependencies) != 2 {
		t.Fatalf("dependency count = %d, want 2", len(root.Dependencies))
	}
	required := root.Dependencies[0]
	if required.Status != capability.DependencyStatusResolved {
		t.Fatalf("required status = %v, want resolved", required.Status)
	}
	if len(required.MatchingProviders) != 2 {
		t.Fatalf("matching providers = %d, want 2", len(required.MatchingProviders))
	}
	if required.MatchingProviders[0].PluginID != "com.example.storage-a" ||
		required.MatchingProviders[1].PluginID != "com.example.storage-b" {
		t.Fatalf("matching providers are not deterministically sorted: %+v", required.MatchingProviders)
	}
	optional := root.Dependencies[1]
	if optional.Status != capability.DependencyStatusMissingOptional || len(optional.MatchingProviders) != 0 {
		t.Fatalf("optional dependency = %+v", optional)
	}

	reversed := append([]capability.DependencyNode(nil), nodes...)
	for left, right := 0, len(reversed)-1; left < right; left, right = left+1, right-1 {
		reversed[left], reversed[right] = reversed[right], reversed[left]
	}
	reorderedEvaluation, err := capability.EvaluateDependencies(reversed)
	if err != nil {
		t.Fatalf("EvaluateDependencies(reversed) error = %v", err)
	}
	if !reflect.DeepEqual(evaluation, reorderedEvaluation) {
		t.Fatalf("evaluation changed with input order:\nfirst:  %+v\nsecond: %+v", evaluation, reorderedEvaluation)
	}
}

func TestDependencyEvaluationConformanceMissingRequired(t *testing.T) {
	nodes := []capability.DependencyNode{{
		PluginID: "com.example.consumer",
		Declaration: conformanceDeclaration("acme.app/run", "1.0.0",
			capability.CapabilityDependency{
				CapabilityID: "acme.storage/read", VersionRequirement: ">=3.0.0", Kind: "required",
			},
		),
	}}
	evaluation, err := capability.EvaluateDependencies(nodes)
	if err != nil {
		t.Fatalf("EvaluateDependencies() error = %v", err)
	}
	if got := evaluation.Nodes[0].Dependencies[0].Status; got != capability.DependencyStatusMissingRequired {
		t.Fatalf("required status = %v, want missing required", got)
	}
}

func TestDependencyEvaluationConformanceRequiredCycle(t *testing.T) {
	nodes := []capability.DependencyNode{
		{
			PluginID: "com.example.alpha",
			Declaration: conformanceDeclaration("acme.alpha/run", "1.0.0",
				capability.CapabilityDependency{
					CapabilityID: "acme.beta/run", VersionRequirement: ">=1.0.0", Kind: "required",
				},
			),
		},
		{
			PluginID: "com.example.beta",
			Declaration: conformanceDeclaration("acme.beta/run", "1.0.0",
				capability.CapabilityDependency{
					CapabilityID: "acme.alpha/run", VersionRequirement: ">=1.0.0", Kind: "required",
				},
			),
		},
	}
	evaluation, err := capability.EvaluateDependencies(nodes)
	if err != nil {
		t.Fatalf("EvaluateDependencies() error = %v", err)
	}
	if len(evaluation.PotentialCycles) != 1 || len(evaluation.PotentialCycles[0]) != 2 {
		t.Fatalf("potential cycles = %+v, want one two-node cycle", evaluation.PotentialCycles)
	}
}

func TestDependencyEvaluationConformanceOptionalCycleIsNotReported(t *testing.T) {
	nodes := []capability.DependencyNode{
		{
			PluginID: "com.example.alpha",
			Declaration: conformanceDeclaration("acme.alpha/run", "1.0.0",
				capability.CapabilityDependency{
					CapabilityID: "acme.beta/run", VersionRequirement: ">=1.0.0", Kind: "optional",
				},
			),
		},
		{
			PluginID: "com.example.beta",
			Declaration: conformanceDeclaration("acme.beta/run", "1.0.0",
				capability.CapabilityDependency{
					CapabilityID: "acme.alpha/run", VersionRequirement: ">=1.0.0", Kind: "optional",
				},
			),
		},
	}
	evaluation, err := capability.EvaluateDependencies(nodes)
	if err != nil {
		t.Fatalf("EvaluateDependencies() error = %v", err)
	}
	if len(evaluation.PotentialCycles) != 0 {
		t.Fatalf("optional-only cycle reported: %+v", evaluation.PotentialCycles)
	}
}

func conformanceDeclaration(
	id string,
	version string,
	dependencies ...capability.CapabilityDependency,
) capability.CapabilityDeclaration {
	return capability.CapabilityDeclaration{
		ID:              id,
		Name:            id,
		ContractVersion: version,
		InvocationMode:  "io.pride.invocation/request-response",
		InputSchemaRef:  "schemas/input.json",
		OutputSchemaRef: "schemas/output.json",
		Dependencies:    dependencies,
	}
}


func TestDependencyEvaluationConformanceDelegatesCoreOwnedCapabilities(t *testing.T) {
	evaluation, err := capability.EvaluateDependencies([]capability.DependencyNode{{
		PluginID: "com.example.consumer",
		Declaration: conformanceDeclaration("acme.app/run", "1.0.0",
			capability.CapabilityDependency{
				CapabilityID: "io.pride/text.generate", VersionRequirement: ">=1.0.0", Kind: "required",
			},
		),
	}})
	if err != nil {
		t.Fatalf("EvaluateDependencies() error = %v", err)
	}
	dependency := evaluation.Nodes[0].Dependencies[0]
	if dependency.Status != capability.DependencyStatusPlatformOwned {
		t.Fatalf("Core-owned dependency status = %v, want platform-owned", dependency.Status)
	}
	if len(dependency.MatchingProviders) != 0 {
		t.Fatalf("Core-owned dependency has Plugin candidates: %+v", dependency.MatchingProviders)
	}
}
