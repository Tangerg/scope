package web

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/tools/internal/toolfunc"
)

const webSearchToolName = "web_search"

func NewSearchTool(searcher Searcher) (toolcontract.Tool, error) {
	if lo.IsNil(searcher) {
		return nil, ErrMissingSearcher
	}
	typed, err := toolfunc.NewConcurrent(
		toolcontract.FuncConfig{Effect: toolcontract.EffectSafe, Name: webSearchToolName, Description: webSearchDescription},
		func(ctx context.Context, request SearchRequest) (*SearchResponse, error) {
			return invokePort(ctx, &request, "search", searcher.Search, NewSearchResponse)
		},
	)
	if err != nil {
		return nil, fmt.Errorf("web: build search tool: %w", err)
	}
	return typed, nil
}

const webSearchDescription = `Search the web for current information. Results include titles, URLs, and snippets.
Use max_results to bound the response. allowed_domains and blocked_domains are mutually exclusive.
Use recency for a relative freshness window. Cite the returned source URLs when using their content.`
