package web

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

const webFetchToolName = "web_fetch"

var _ toolcontract.Tool = (*FetchTool)(nil)

// fetchFunc is embedded under an unexported name so the tool keeps its
// Func private while promoting the Tool methods.
type fetchFunc = toolcontract.Func[FetchRequest, *FetchResponse]

type FetchTool struct {
	fetchFunc
	fetcher Fetcher
}

func NewFetchTool(fetcher Fetcher) (*FetchTool, error) {
	if lo.IsNil(fetcher) {
		return nil, ErrMissingFetcher
	}
	f := &FetchTool{fetcher: fetcher}
	typed, err := toolcontract.NewFunc(
		toolcontract.FuncConfig{Effect: toolcontract.EffectSafe, Name: webFetchToolName, Description: webFetchDescription},
		f.fetch,
	)
	if err != nil {
		return nil, fmt.Errorf("web: build fetch tool: %w", err)
	}
	f.fetchFunc = typed
	return f, nil
}

func (f *FetchTool) fetch(ctx context.Context, request FetchRequest) (*FetchResponse, error) {
	return invokePort(ctx, &request, "fetch", f.fetcher.Fetch, newFetchResponse)
}

const webFetchDescription = `Fetch a fully formed HTTP(S) URL. Returns page content in markdown (default), html, or text format.
Use this to read a supplied URL or inspect a search result beyond its snippet.
Network access, authentication, redirects, and JavaScript rendering depend on the configured fetcher.`

func (*FetchTool) ConcurrencyPolicy() func(toolcontract.Invocation) (string, bool) {
	return func(toolcontract.Invocation) (string, bool) { return "", true }
}
