package interaction

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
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
)

type DiscoveryConfig struct {
	// Mode selects a native protocol. With the zero mode, Searcher may provide
	// portable discovery. Client mode requires Searcher or a bound DiscoveryTool
	// exposed as chat.ToolSearchName.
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
		clientSearch := config.Mode == chat.ToolDiscoveryClient && name == chat.ToolSearchName
		if (entry.project != nil) != clientSearch {
			return nil, errors.New("native discovery requires a disclosure projection exactly on the client search tool")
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

// ToolSearcher returns ranked names from the directory. A successful empty
// slice is a search miss. A ToolSet accepts up to 32 distinct hits.
type ToolSearcher interface {
	Search(ctx context.Context, query string, directory ToolDirectory) ([]string, error)
}

func newSearchTool(manifest toolManifest, searcher ToolSearcher) (searchTool, error) {
	if lo.IsNil(searcher) {
		return searchTool{}, errors.New("tool searcher is typed nil")
	}
	var candidates []ToolCandidate
	for name, entry := range manifest.entries {
		if entry.deferred() {
			definition := entry.contract.Definition()
			candidates = append(candidates, ToolCandidate{Name: name, Description: definition.Description})
		}
	}
	if len(candidates) == 0 {
		return searchTool{}, errors.New("tool search requires a deferred entry")
	}
	// Binding has already admitted unique model names and UTF-8 descriptions.
	directory := sortedToolDirectory(candidates)
	call, err := tool.NewFunc(tool.FuncConfig{
		Name: chat.ToolSearchName, Description: "Find deferred tools by their purpose. Matching tools become available after the search result.",
	}, func(ctx context.Context, input searchInput) (chat.ToolDiscoveryResult, error) {
		return searchCatalog(ctx, input.Query, searcher, directory)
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

func searchCatalog(ctx context.Context, query string, searcher ToolSearcher, directory ToolDirectory) (chat.ToolDiscoveryResult, error) {
	query = strings.TrimSpace(query)
	if len(query) > maxSearchQueryBytes || query == "" || !utf8.ValidString(query) {
		return chat.ToolDiscoveryResult{}, errors.New("tool search requires a nonempty bounded UTF-8 query")
	}
	names, err := searcher.Search(ctx, query, directory)
	if err != nil {
		return chat.ToolDiscoveryResult{}, err
	}
	if names == nil {
		names = []string{}
	}
	if err := validateSearchReply(names); err != nil {
		return chat.ToolDiscoveryResult{}, err
	}
	output := chat.ToolDiscoveryResult{Loaded: slices.Clone(names)}
	if validationErr := output.Validate(); validationErr != nil {
		return chat.ToolDiscoveryResult{}, validationErr
	}
	for _, name := range output.Loaded {
		if _, found := directory.Lookup(name); !found {
			return chat.ToolDiscoveryResult{}, errors.New("tool search returned a name outside the deferred directory")
		}
	}
	return output, nil
}

// The count and the model name grammar together bound the encoded reply.
func validateSearchReply(names []string) error {
	if names == nil {
		return errors.New("tool search result requires an explicit loaded array")
	}
	if len(names) > maxSearchNames {
		return errors.New("tool search returned too many matches")
	}
	return nil
}

func (searchTool) DiscoveryProjection() func(tool.Output) (*chat.ToolDiscoveryResult, error) {
	return discoveryFromSearch
}

func discoveryFromSearch(result tool.Output) (*chat.ToolDiscoveryResult, error) {
	var output chat.ToolDiscoveryResult
	if err := jsonv2.Unmarshal(result.Details, &output, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, err
	}
	if err := validateSearchReply(output.Loaded); err != nil {
		return nil, err
	}
	return &output, nil
}
