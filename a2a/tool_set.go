package a2a

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/a2aproject/a2a-go/v2/a2aclient"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

// ToolSet holds one tool for each remote agent, and the clients that the tools
// use until Close.
type ToolSet struct {
	clients   []*a2aclient.Client
	tools     []toolcontract.Tool
	closeOnce sync.Once
	closeErr  error
}

// OpenToolSet fetches the card of each endpoint and connects to its agent. If
// one of them fails, it closes the clients it has opened.
func OpenToolSet(ctx context.Context, endpoints ...Endpoint) (*ToolSet, error) {
	toolSet := &ToolSet{}
	seen := make(map[string]struct{}, len(endpoints))
	for _, endpoint := range endpoints {
		if !endpoint.Effect.Valid() {
			return nil, errors.Join(fmt.Errorf("%w: invalid endpoint effect", toolcontract.ErrInvalidDefinition), toolSet.Close())
		}
		client, card, err := dial(ctx, endpoint)
		if err != nil {
			return nil, errors.Join(err, toolSet.Close())
		}
		toolSet.clients = append(toolSet.clients, client)

		remote, err := newRemoteTool(remoteToolConfig{
			client: client, card: card, name: endpoint.Name,
			concurrencyPolicy:    endpoint.ConcurrencyPolicy,
			effect:               endpoint.Effect,
			cardURL:              endpoint.CardURL,
			continuationIdentity: endpoint.ContinuationIdentity,
		})
		if err != nil {
			return nil, errors.Join(err, toolSet.Close())
		}
		name := remote.Definition().Name
		if _, dup := seen[name]; dup {
			err := fmt.Errorf("a2a: duplicate remote-agent tool name %q", name)
			return nil, errors.Join(err, toolSet.Close())
		}
		seen[name] = struct{}{}
		toolSet.tools = append(toolSet.tools, remote)
	}
	return toolSet, nil
}

// Tools returns the tools in the order of the endpoints.
func (t *ToolSet) Tools() []toolcontract.Tool {
	if t == nil {
		return nil
	}
	return slices.Clone(t.tools)
}

// Close closes the clients. Calling it again returns the same error.
func (t *ToolSet) Close() error {
	if t == nil {
		return nil
	}
	t.closeOnce.Do(func() {
		var errs []error
		for _, client := range slices.Backward(t.clients) {
			if err := client.Destroy(); err != nil {
				errs = append(errs, err)
			}
		}
		t.closeErr = errors.Join(errs...)
	})
	return t.closeErr
}
