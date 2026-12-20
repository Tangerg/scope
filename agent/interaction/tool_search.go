package interaction

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

const (
	maxSearchQueryBytes = 1024
	maxSearchNames      = 32
	maxSearchReplyBytes = 8192
)

type DiscoveryConfig struct {
	// Mode selects a native protocol. With the zero mode, Searcher may provide
	// portable discovery.
	Mode   chat.ToolDiscoveryMode
	Groups []chat.ToolGroup
	// Searcher provides portable or client-executed search over the frozen directory.
	Searcher ToolSearcher
}

func freezeDiscovery(manifest toolManifest, config DiscoveryConfig) (*chat.ToolDiscovery, error) {
	if config.Mode == "" {
		if len(config.Groups) != 0 {
			return nil, errors.New("tool groups require native discovery")
		}
		return nil, nil
	}
	if config.Mode == chat.ToolDiscoveryHosted && config.Searcher != nil {
		return nil, errors.New("hosted discovery excludes a local searcher")
	}
	discovery := &chat.ToolDiscovery{Mode: config.Mode, Groups: config.Groups}
	for name, entry := range manifest.entries {
		if entry.project != nil && (config.Mode != chat.ToolDiscoveryClient || entry.contract.Name() != chat.ToolSearchName) {
			return nil, errors.New("native discovery requires its declared search authority")
		}
		if entry.deferred() {
			discovery.Deferred = append(discovery.Deferred, manifest.modelDefinition(name))
		}
	}
	slices.SortFunc(discovery.Deferred, func(a, b tool.Definition) int { return strings.Compare(a.Name, b.Name) })
	if err := discovery.ValidateFor(manifest.initialDefinitions()); err != nil {
		return nil, err
	}
	return discovery.Clone(), nil
}

// ToolCandidate is the read-only search projection of one deferred entry.
// Name is the exact name an Interaction offers the model for that tool.
type ToolCandidate struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// ToolSearcher returns ranked names from candidates. A successful empty slice
// is a search miss. The ToolSet owns candidate scope and validates every hit.
type ToolSearcher interface {
	Search(ctx context.Context, query string, candidates []ToolCandidate) ([]string, error)
}

func newSearchTool(manifest toolManifest, searcher ToolSearcher) (searchTool, error) {
	if lo.IsNil(searcher) {
		return searchTool{}, errors.New("tool searcher is typed nil")
	}
	var candidates []ToolCandidate
	names := make(map[string]struct{})
	for name, entry := range manifest.entries {
		if entry.deferred() {
			definition := entry.contract.Definition()
			candidates = append(candidates, ToolCandidate{Name: name, Description: definition.Description})
			names[name] = struct{}{}
		}
	}
	if len(candidates) == 0 {
		return searchTool{}, errors.New("tool search requires a deferred entry")
	}
	slices.SortFunc(candidates, func(left, right ToolCandidate) int { return strings.Compare(left.Name, right.Name) })
	call, err := tool.NewFunc(tool.FuncConfig{
		Name: chat.ToolSearchName, Description: "Find deferred tools by their purpose. Matching tools become available after the search result.",
	}, func(ctx context.Context, input searchInput) (chat.ToolDiscoveryResult, error) {
		return searchCatalog(ctx, input.Query, searcher, candidates, names)
	})
	if err != nil {
		return searchTool{}, err
	}
	return searchTool{Tool: call}, nil
}

type searchInput struct {
	Query string `json:"query"`
}

type searchTool struct {
	tool.Tool
}

func searchCatalog(ctx context.Context, query string, searcher ToolSearcher, candidates []ToolCandidate, directory map[string]struct{}) (chat.ToolDiscoveryResult, error) {
	query = strings.TrimSpace(query)
	if len(query) > maxSearchQueryBytes || query == "" || !utf8.ValidString(query) {
		return chat.ToolDiscoveryResult{}, errors.New("tool search requires a nonempty bounded UTF-8 query")
	}
	names, err := searcher.Search(ctx, query, slices.Clone(candidates))
	if err != nil {
		return chat.ToolDiscoveryResult{}, err
	}
	if len(names) > maxSearchNames {
		return chat.ToolDiscoveryResult{}, errors.New("tool search returned too many matches")
	}
	output := chat.ToolDiscoveryResult{Loaded: append([]string{}, names...)}
	if validationErr := output.Validate(); validationErr != nil {
		return chat.ToolDiscoveryResult{}, validationErr
	}
	for _, name := range names {
		if _, found := directory[name]; !found {
			return chat.ToolDiscoveryResult{}, errors.New("tool search returned a name outside the deferred directory")
		}
	}
	encoded, err := jsonv2.Marshal(output)
	if err != nil {
		return chat.ToolDiscoveryResult{}, err
	}
	if len(encoded) > maxSearchReplyBytes {
		return chat.ToolDiscoveryResult{}, errors.New("tool search reply exceeds its encoding budget")
	}
	return output, nil
}

func (searchTool) DiscoveryProjection() func(tool.Output) (*chat.ToolDiscoveryResult, error) {
	return discoveryFromSearch
}

func discoveryFromSearch(result tool.Output) (*chat.ToolDiscoveryResult, error) {
	var output chat.ToolDiscoveryResult
	if err := jsonv2.Unmarshal(result.Details, &output, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, err
	}
	if output.Loaded == nil {
		return nil, fmt.Errorf("tool search result requires an explicit loaded array")
	}
	return &output, nil
}
