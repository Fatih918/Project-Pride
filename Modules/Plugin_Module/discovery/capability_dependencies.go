package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"pride-plugin-module/capability"
	"pride-plugin-module/domain"
)

const (
	MaxDependencyRootPlugins    = 64
	dependencyCandidatePageSize = 100
)

var (
	ErrInvalidDependencyQuery = errors.New("invalid capability dependency evaluation query")
	ErrNoCapabilityContracts  = errors.New("root Plugin has no versioned capability contracts")
)

// CapabilityDependencyQuery requests a bounded dependency evaluation rooted at
// one or more installed Plugins. Matching providers are discovered recursively.
type CapabilityDependencyQuery struct {
	RootPluginIDs []string
}

// EvaluateCapabilityDependencies discovers the transitive declaration graph
// for the requested root Plugins and evaluates it using the capability domain
// evaluator. It reports every compatible candidate; it does not select a
// provider, filter by lifecycle state, authorize, compose, or invoke.
func (s *Service) EvaluateCapabilityDependencies(
	ctx context.Context,
	query CapabilityDependencyQuery,
) (capability.DependencyEvaluation, error) {
	if len(query.RootPluginIDs) == 0 || len(query.RootPluginIDs) > MaxDependencyRootPlugins {
		return capability.DependencyEvaluation{}, fmt.Errorf("%w: root Plugin count must be between 1 and %d",
			ErrInvalidDependencyQuery, MaxDependencyRootPlugins)
	}

	rootIDs := append([]string(nil), query.RootPluginIDs...)
	seenRoots := make(map[string]struct{}, len(rootIDs))
	for _, id := range rootIDs {
		if strings.TrimSpace(id) == "" {
			return capability.DependencyEvaluation{}, fmt.Errorf("%w: root Plugin ID is required", ErrInvalidDependencyQuery)
		}
		if _, exists := seenRoots[id]; exists {
			return capability.DependencyEvaluation{}, fmt.Errorf("%w: duplicate root Plugin ID", ErrInvalidDependencyQuery)
		}
		seenRoots[id] = struct{}{}
	}
	sortStrings(rootIDs)

	// Read the installed registry once. Root declarations and every recursive
	// candidate query below must observe this same snapshot.
	plugins, err := s.repository.List(ctx)
	if err != nil {
		return capability.DependencyEvaluation{}, err
	}
	pluginsByID := make(map[domain.PluginID]domain.Plugin, len(plugins))
	for _, plugin := range plugins {
		pluginsByID[plugin.ID] = plugin
	}

	nodes := make([]capability.DependencyNode, 0)
	queued := make([]capability.DependencyNode, 0)
	seenNodes := make(map[string]struct{})
	for _, id := range rootIDs {
		if err := ctx.Err(); err != nil {
			return capability.DependencyEvaluation{}, err
		}
		plugin, exists := pluginsByID[domain.PluginID(id)]
		if !exists {
			return capability.DependencyEvaluation{}, fmt.Errorf("%w: %s", ErrPluginNotFound, id)
		}
		declarations, err := validatedDomainContracts(plugin.ID, plugin.Protected.CapabilityContracts)
		if err != nil {
			return capability.DependencyEvaluation{}, err
		}
		if len(declarations) == 0 {
			return capability.DependencyEvaluation{}, fmt.Errorf("%w: %s", ErrNoCapabilityContracts, id)
		}
		for _, declaration := range declarations {
			node := capability.DependencyNode{PluginID: string(plugin.ID), Declaration: declaration}
			if err := appendDependencyNode(&nodes, &queued, seenNodes, node); err != nil {
				return capability.DependencyEvaluation{}, err
			}
		}
	}

	type candidateCacheEntry struct {
		nodes []capability.DependencyNode
	}
	candidateCache := make(map[string]candidateCacheEntry)
	for len(queued) > 0 {
		if err := ctx.Err(); err != nil {
			return capability.DependencyEvaluation{}, err
		}
		current := queued[0]
		queued = queued[1:]
		for _, dependency := range current.Declaration.Dependencies {
			if capability.IsPlatformOwnedCapabilityID(dependency.CapabilityID) {
				continue
			}
			cacheKey := dependency.CapabilityID + "\x00" + dependency.VersionRequirement
			cached, ok := candidateCache[cacheKey]
			if !ok {
				discovered, err := s.findAllDependencyCandidates(ctx, plugins, dependency.CapabilityID, dependency.VersionRequirement)
				if err != nil {
					return capability.DependencyEvaluation{}, err
				}
				cached = candidateCacheEntry{nodes: discovered}
				candidateCache[cacheKey] = cached
			}
			for _, candidate := range cached.nodes {
				if err := appendDependencyNode(&nodes, &queued, seenNodes, candidate); err != nil {
					return capability.DependencyEvaluation{}, err
				}
			}
		}
	}

	return capability.EvaluateDependencies(nodes)
}

func (s *Service) findAllDependencyCandidates(
	ctx context.Context,
	plugins []domain.Plugin,
	capabilityID string,
	versionRequirement string,
) ([]capability.DependencyNode, error) {
	result := make([]capability.DependencyNode, 0)
	pageToken := ""
	parsedRequirement, err := capability.ParseVersionRequirement(versionRequirement)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid dependency version requirement", ErrInvalidCapabilityMetadata)
	}
	pageSize, err := normalizePageSize(dependencyCandidatePageSize)
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := findCapabilityCandidatesInSnapshot(plugins, CapabilityCandidateQuery{
			CapabilityID:       capabilityID,
			VersionRequirement: versionRequirement,
			PageSize:           dependencyCandidatePageSize,
			PageToken:          pageToken,
		}, &parsedRequirement, pageSize)
		if err != nil {
			return nil, err
		}
		for _, candidate := range page.Candidates {
			declarations, err := validatedDomainContracts(domain.PluginID(candidate.PluginID), []domain.CapabilityContract{candidate.Contract})
			if err != nil {
				return nil, err
			}
			if len(declarations) != 1 {
				return nil, fmt.Errorf("%w: candidate declaration missing", ErrInvalidCapabilityMetadata)
			}
			result = append(result, capability.DependencyNode{
				PluginID: candidate.PluginID, Declaration: declarations[0],
			})
			if len(result) > capability.MaxDependencyGraphNodes {
				return nil, capability.ErrDependencyGraphTooLarge
			}
		}
		if page.NextPageToken == "" {
			return result, nil
		}
		pageToken = page.NextPageToken
	}
}

func validatedDomainContracts(
	pluginID domain.PluginID,
	contracts []domain.CapabilityContract,
) ([]capability.CapabilityDeclaration, error) {
	declarations := make([]capability.CapabilityDeclaration, 0, len(contracts))
	for _, contract := range contracts {
		document, err := json.Marshal(contract)
		if err != nil {
			return nil, fmt.Errorf("%w: encode capability metadata for Plugin %q", ErrInvalidCapabilityMetadata, pluginID)
		}
		declaration, err := capability.ValidateDeclaration(document)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid capability declaration for Plugin %q: %v",
				ErrInvalidCapabilityMetadata, pluginID, err)
		}
		declarations = append(declarations, declaration)
	}
	if err := capability.ValidateDeclarationSet(declarations); err != nil {
		return nil, fmt.Errorf("%w: invalid declaration set for Plugin %q", ErrInvalidCapabilityMetadata, pluginID)
	}
	return declarations, nil
}

func appendDependencyNode(
	nodes *[]capability.DependencyNode,
	queue *[]capability.DependencyNode,
	seen map[string]struct{},
	node capability.DependencyNode,
) error {
	key := node.PluginID + "\x00" + node.Declaration.ID + "\x00" + node.Declaration.ContractVersion
	if _, exists := seen[key]; exists {
		return nil
	}
	if len(*nodes) >= capability.MaxDependencyGraphNodes {
		return capability.ErrDependencyGraphTooLarge
	}
	seen[key] = struct{}{}
	*nodes = append(*nodes, node)
	*queue = append(*queue, node)
	return nil
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}
