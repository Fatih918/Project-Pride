package capability

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

const MaxDependencyGraphNodes = MaxCapabilityDeclarations

var (
	ErrInvalidDependencyGraph  = errors.New("invalid capability dependency graph")
	ErrDependencyGraphTooLarge = errors.New("capability dependency graph exceeds limits")
)

type DependencyStatus uint8

const (
	DependencyStatusUnspecified DependencyStatus = iota
	DependencyStatusResolved
	DependencyStatusMissingRequired
	DependencyStatusMissingOptional
	DependencyStatusPlatformOwned
)

// DependencyNode is one validated capability declaration supplied by a
// Plugin. PluginID identifies the immutable Plugin release that declared it.
type DependencyNode struct {
	PluginID    string
	Declaration CapabilityDeclaration
}

// DependencyProvider is a catalog entry satisfying a dependency's
// capability ID and version requirement. It is descriptive, not selected.
type DependencyProvider struct {
	PluginID        string
	CapabilityID    string
	ContractVersion string
}

// DependencyResult describes one declared dependency and all matching
// catalog candidates. It never chooses one candidate.
type DependencyResult struct {
	CapabilityID       string
	VersionRequirement string
	Kind               string
	Status             DependencyStatus
	MatchingProviders  []DependencyProvider
}

// DependencyNodeResult contains the evaluation of one declaration.
type DependencyNodeResult struct {
	PluginID        string
	CapabilityID    string
	ContractVersion string
	Dependencies    []DependencyResult
}

// DependencyEvaluation reports missing requirements and potential required
// dependency cycles. A cycle is potential when multiple providers exist;
// Core still owns final provider selection and composition decisions.
type DependencyEvaluation struct {
	Nodes           []DependencyNodeResult
	PotentialCycles [][]DependencyProvider
}

// EvaluateDependencies evaluates declarations against a bounded catalog.
// It validates the supplied typed declarations, checks SemVer requirements,
// and builds a declaration-level dependency graph. It performs no provider
// selection, authorization, lifecycle filtering, or invocation.
func EvaluateDependencies(nodes []DependencyNode) (DependencyEvaluation, error) {
	if len(nodes) > MaxDependencyGraphNodes {
		return DependencyEvaluation{}, ErrDependencyGraphTooLarge
	}

	ordered := append([]DependencyNode(nil), nodes...)
	sort.Slice(ordered, func(i, j int) bool {
		return dependencyNodeKey(ordered[i]) < dependencyNodeKey(ordered[j])
	})

	versions := make([]Version, len(ordered))
	keys := make(map[string]int, len(ordered))
	providers := make(map[string][]int)
	for i, node := range ordered {
		if !validDependencyPluginID(node.PluginID) {
			return DependencyEvaluation{}, fmt.Errorf("%w: invalid Plugin ID", ErrInvalidDependencyGraph)
		}
		if err := ValidateID(node.Declaration.ID); err != nil {
			return DependencyEvaluation{}, fmt.Errorf("%w: invalid capability ID", ErrInvalidDependencyGraph)
		}
		version, err := ParseVersion(node.Declaration.ContractVersion)
		if err != nil {
			return DependencyEvaluation{}, fmt.Errorf("%w: invalid contract version", ErrInvalidDependencyGraph)
		}
		if err := validateDependencies(node.Declaration.ID, node.Declaration.Dependencies); err != nil {
			return DependencyEvaluation{}, fmt.Errorf("%w: invalid dependency declaration", ErrInvalidDependencyGraph)
		}
		key := dependencyNodeKey(node)
		if _, exists := keys[key]; exists {
			return DependencyEvaluation{}, fmt.Errorf("%w: duplicate declaration node", ErrInvalidDependencyGraph)
		}
		keys[key] = i
		versions[i] = version
		providers[node.Declaration.ID] = append(providers[node.Declaration.ID], i)
	}

	adjacency := make([][]int, len(ordered))
	evaluation := DependencyEvaluation{Nodes: make([]DependencyNodeResult, 0, len(ordered))}
	for i, node := range ordered {
		result := DependencyNodeResult{
			PluginID: node.PluginID, CapabilityID: node.Declaration.ID,
			ContractVersion: node.Declaration.ContractVersion,
			Dependencies:    make([]DependencyResult, 0, len(node.Declaration.Dependencies)),
		}
		for _, dependency := range node.Declaration.Dependencies {
			dependencyResult := DependencyResult{
				CapabilityID:       dependency.CapabilityID,
				VersionRequirement: dependency.VersionRequirement,
				Kind:               dependency.Kind,
				MatchingProviders:  make([]DependencyProvider, 0),
			}
			if IsPlatformOwnedCapabilityID(dependency.CapabilityID) {
				dependencyResult.Status = DependencyStatusPlatformOwned
				result.Dependencies = append(result.Dependencies, dependencyResult)
				continue
			}
			requirement, _ := ParseVersionRequirement(dependency.VersionRequirement)
			for _, candidateIndex := range providers[dependency.CapabilityID] {
				if requirement.Matches(versions[candidateIndex]) {
					candidate := ordered[candidateIndex]
					dependencyResult.MatchingProviders = append(dependencyResult.MatchingProviders, DependencyProvider{
						PluginID:        candidate.PluginID,
						CapabilityID:    candidate.Declaration.ID,
						ContractVersion: candidate.Declaration.ContractVersion,
					})
					if dependency.Kind == "required" {
						adjacency[i] = append(adjacency[i], candidateIndex)
					}
				}
			}
			sort.Slice(dependencyResult.MatchingProviders, func(a, b int) bool {
				return providerKey(dependencyResult.MatchingProviders[a]) < providerKey(dependencyResult.MatchingProviders[b])
			})
			if len(dependencyResult.MatchingProviders) > 0 {
				dependencyResult.Status = DependencyStatusResolved
			} else if dependency.Kind == "required" {
				dependencyResult.Status = DependencyStatusMissingRequired
			} else {
				dependencyResult.Status = DependencyStatusMissingOptional
			}
			result.Dependencies = append(result.Dependencies, dependencyResult)
		}
		evaluation.Nodes = append(evaluation.Nodes, result)
	}

	evaluation.PotentialCycles = findPotentialCycles(ordered, adjacency)
	return evaluation, nil
}

// IsPlatformOwnedCapabilityID identifies references in PRIDE's reserved
// Core-owned namespace. Plugin catalog evaluation delegates these references
// to Core instead of treating them as missing Plugin providers.
func IsPlatformOwnedCapabilityID(id string) bool {
	return strings.HasPrefix(id, "io.pride/") || strings.HasPrefix(id, "io.pride.")
}

func validDependencyPluginID(id string) bool {
	if len(id) == 0 || len(id) > 255 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x21 || id[i] > 0x7e {
			return false
		}
	}
	return true
}

func dependencyNodeKey(node DependencyNode) string {
	return node.PluginID + "\x00" + node.Declaration.ID + "\x00" + node.Declaration.ContractVersion
}

func providerKey(provider DependencyProvider) string {
	return provider.PluginID + "\x00" + provider.CapabilityID + "\x00" + provider.ContractVersion
}

func findPotentialCycles(nodes []DependencyNode, adjacency [][]int) [][]DependencyProvider {
	index := 0
	indices := make([]int, len(nodes))
	lowlink := make([]int, len(nodes))
	onStack := make([]bool, len(nodes))
	for i := range indices {
		indices[i] = -1
	}
	stack := make([]int, 0, len(nodes))
	cycles := make([][]DependencyProvider, 0)

	var visit func(int)
	visit = func(vertex int) {
		indices[vertex] = index
		lowlink[vertex] = index
		index++
		stack = append(stack, vertex)
		onStack[vertex] = true

		for _, neighbor := range adjacency[vertex] {
			if indices[neighbor] == -1 {
				visit(neighbor)
				if lowlink[neighbor] < lowlink[vertex] {
					lowlink[vertex] = lowlink[neighbor]
				}
			} else if onStack[neighbor] && indices[neighbor] < lowlink[vertex] {
				lowlink[vertex] = indices[neighbor]
			}
		}

		if lowlink[vertex] != indices[vertex] {
			return
		}
		component := make([]int, 0)
		for {
			last := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[last] = false
			component = append(component, last)
			if last == vertex {
				break
			}
		}
		if len(component) == 1 && !hasEdge(adjacency[component[0]], component[0]) {
			return
		}
		cycle := make([]DependencyProvider, 0, len(component))
		for _, member := range component {
			node := nodes[member]
			cycle = append(cycle, DependencyProvider{
				PluginID:        node.PluginID,
				CapabilityID:    node.Declaration.ID,
				ContractVersion: node.Declaration.ContractVersion,
			})
		}
		sort.Slice(cycle, func(i, j int) bool { return providerKey(cycle[i]) < providerKey(cycle[j]) })
		cycles = append(cycles, cycle)
	}

	for vertex := range nodes {
		if indices[vertex] == -1 {
			visit(vertex)
		}
	}
	sort.Slice(cycles, func(i, j int) bool {
		return providerKey(cycles[i][0]) < providerKey(cycles[j][0])
	})
	return cycles
}

func hasEdge(edges []int, target int) bool {
	for _, edge := range edges {
		if edge == target {
			return true
		}
	}
	return false
}
