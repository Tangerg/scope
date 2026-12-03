package web

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/tools/internal/toolfunc"
)

const webFetchToolName = "web_fetch"

func NewFetchTool(fetcher Fetcher) (toolcontract.Tool, error) {
	if lo.IsNil(fetcher) {
		return nil, ErrMissingFetcher
	}
	typed, err := toolfunc.NewConcurrent(
		toolcontract.FuncConfig{Effect: toolcontract.EffectSafe, Name: webFetchToolName, Description: webFetchDescription},
		func(ctx context.Context, request FetchRequest) (*FetchResponse, error) {
			return invokePort(ctx, &request, "fetch", fetcher.Fetch, NewFetchResponse)
		},
	)
	if err != nil {
		return nil, fmt.Errorf("web: build fetch tool: %w", err)
	}
	return typed, nil
}

const webFetchDescription = `Fetch a fully formed HTTP(S) URL. Returns page content in markdown (default), html, or text format.
Use this to read a supplied URL or inspect a search result beyond its snippet.
Network access, authentication, redirects, and JavaScript rendering depend on the configured fetcher.`
