package discovery

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"pride-plugin-module/capability"
	"pride-plugin-module/domain"
)

var ErrInvalidCapabilityMetadata = errors.New("invalid persisted capability metadata")

// CapabilityCandidateQuery requests declarations that may provide one
// versioned capability contract. A candidate is descriptive metadata only;
// this query does not select a provider or establish runtime availability.
type CapabilityCandidateQuery struct {
	CapabilityID       string
	VersionRequirement string
	PageSize           int32
	PageToken          string
}

// CapabilityCandidate identifies a Plugin declaration that matches a
// capability ID and optional SemVer requirement. It is not an authorization
// decision or an execution-ready provider selection.
type CapabilityCandidate struct {
	PluginID      string
	PluginVersion string
	PluginType    domain.PluginType
	Contract      domain.CapabilityContract
}

type CapabilityCandidatePage struct {
	Candidates    []CapabilityCandidate
	NextPageToken string
}

// FindCapabilityCandidates lists versioned declarations matching the query.
// Disabled or unavailable Plugins are not filtered: lifecycle eligibility,
// policy, and final provider selection belong to the platform Core.
func (s *Service) FindCapabilityCandidates(
	ctx context.Context,
	query CapabilityCandidateQuery,
) (CapabilityCandidatePage, error) {
	if err := ctx.Err(); err != nil {
		return CapabilityCandidatePage{}, err
	}
	if strings.TrimSpace(query.CapabilityID) == "" || capability.ValidateID(query.CapabilityID) != nil {
		return CapabilityCandidatePage{}, fmt.Errorf("%w: invalid capability ID", ErrInvalidQuery)
	}
	pageSize, err := normalizePageSize(query.PageSize)
	if err != nil {
		return CapabilityCandidatePage{}, err
	}

	var requirement *capability.VersionRequirement
	if query.VersionRequirement != "" {
		parsed, parseErr := capability.ParseVersionRequirement(query.VersionRequirement)
		if parseErr != nil {
			return CapabilityCandidatePage{}, fmt.Errorf("%w: invalid version requirement", ErrInvalidQuery)
		}
		requirement = &parsed
	}

	plugins, err := s.repository.List(ctx)
	if err != nil {
		return CapabilityCandidatePage{}, err
	}
	return findCapabilityCandidatesInSnapshot(plugins, query, requirement, pageSize)
}

// findCapabilityCandidatesInSnapshot evaluates a candidate query against one
// caller-owned registry snapshot. Callers performing multi-query operations
// can reuse the same snapshot to prevent cross-query registry drift.
func findCapabilityCandidatesInSnapshot(
	plugins []domain.Plugin,
	query CapabilityCandidateQuery,
	requirement *capability.VersionRequirement,
	pageSize int,
) (CapabilityCandidatePage, error) {
	matches := make([]domain.Plugin, 0)
	for _, plugin := range plugins {
		var selected *domain.CapabilityContract
		found := false
		for i := range plugin.Protected.CapabilityContracts {
			contract := &plugin.Protected.CapabilityContracts[i]
			if contract.ID != query.CapabilityID {
				continue
			}
			if found {
				return CapabilityCandidatePage{}, fmt.Errorf("%w: duplicate capability %q in Plugin %q",
					ErrInvalidCapabilityMetadata, query.CapabilityID, plugin.ID)
			}
			found = true
			if capability.ValidateID(contract.ID) != nil {
				return CapabilityCandidatePage{}, fmt.Errorf("%w: invalid capability identifier in Plugin %q",
					ErrInvalidCapabilityMetadata, plugin.ID)
			}
			version, versionErr := capability.ParseVersion(contract.ContractVersion)
			if versionErr != nil {
				return CapabilityCandidatePage{}, fmt.Errorf("%w: invalid contract version in Plugin %q",
					ErrInvalidCapabilityMetadata, plugin.ID)
			}
			if requirement == nil || requirement.Matches(version) {
				selected = contract
			}
		}
		if selected != nil {
			matches = append(matches, plugin)
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].ID < matches[j].ID })

	filter := "capability-contract:" + query.CapabilityID + ":" + query.VersionRequirement
	digest, err := snapshotDigest(matches, filter)
	if err != nil {
		return CapabilityCandidatePage{}, err
	}
	offset, err := decodePageToken(query.PageToken, digest, len(matches))
	if err != nil {
		return CapabilityCandidatePage{}, err
	}
	page, next := paginate(matches, pageSize, offset, digest)

	candidates := make([]CapabilityCandidate, 0, len(page))
	for _, plugin := range page {
		for _, contract := range plugin.Protected.CapabilityContracts {
			if contract.ID == query.CapabilityID {
				version, _ := capability.ParseVersion(contract.ContractVersion)
				if requirement == nil || requirement.Matches(version) {
					candidates = append(candidates, CapabilityCandidate{
						PluginID:      string(plugin.ID),
						PluginVersion: plugin.Manifest.Version,
						PluginType:    plugin.Type,
						Contract:      contract,
					})
				}
				break
			}
		}
	}
	return CapabilityCandidatePage{Candidates: candidates, NextPageToken: next}, nil
}
