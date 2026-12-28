package mcp

import (
	"context"
	"crypto/rand"
	"fmt"
	"iter"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/httpguard"
)

type ToolSource struct {
	Name string

	// Session must be initialized, and must stay open while its tools are in
	// use. The caller closes it.
	Session *sdkmcp.ClientSession
}

// ToolConcurrencyPolicy is the policy of a
// [github.com/Tangerg/scope/agent/interaction.ConcurrentTool]. The annotations
// are unverified claims of the server.
type ToolConcurrencyPolicy func(
	sourceName, remoteName string,
	annotations sdkmcp.ToolAnnotations,
	invocation tool.Invocation,
) (key string, concurrent bool)

// PublicToolNameFunc returns the name of a discovered tool, which must be
// unique across all sources.
type PublicToolNameFunc func(sourceName, remoteName string) string

// ToolEffectPolicy returns what replaying a call of the tool does. It is called
// once, when the tool is discovered. The annotations are unverified claims of
// the server, and IdempotentHint does not mean that the server deduplicates
// calls by key.
type ToolEffectPolicy func(sourceName, remoteName string, annotations sdkmcp.ToolAnnotations) tool.Effect

type ToolDiscoveryConfig struct {
	EffectPolicy ToolEffectPolicy
	// PublicName names the tools. Nil joins the escaped names of the source and
	// the tool with a slash.
	PublicName PublicToolNameFunc

	RequestMeta RequestMetaFunc

	ConcurrencyPolicy ToolConcurrencyPolicy
}

func (t ToolDiscoveryConfig) publicName(sourceName, remoteName string) string {
	if t.PublicName != nil {
		return t.PublicName(sourceName, remoteName)
	}
	if sourceName == "" {
		return httpguard.PathSegment(remoteName)
	}
	return httpguard.PathSegment(sourceName) + "/" + httpguard.PathSegment(remoteName)
}

// DiscoverTools yields the tools of each source in turn and stops at the first
// error, such as [tool.ErrDuplicateTool] for two tools with the same name.
func DiscoverTools(ctx context.Context, sources []ToolSource, config ToolDiscoveryConfig) iter.Seq2[RemoteTool, error] {
	return func(yield func(RemoteTool, error) bool) {
		seen := make(map[string]struct{})
		for index, source := range sources {
			if source.Session == nil {
				yield(nil, fmt.Errorf("%w: tool source %d %q", ErrNilSession, index, source.Name))
				return
			}
			for descriptor, err := range source.Session.Tools(ctx, nil) {
				if err != nil {
					yield(nil, fmt.Errorf("mcp: list tools from source %q: %w", source.Name, err))
					return
				}
				if descriptor == nil {
					yield(nil, fmt.Errorf("mcp: source %q returned a nil tool descriptor", source.Name))
					return
				}
				executable, err := config.bind(source, *descriptor)
				if err != nil {
					yield(nil, err)
					return
				}
				name := executable.Definition().Name
				if _, exists := seen[name]; exists {
					yield(nil, fmt.Errorf("%w: mcp: source %q names a second tool %q", tool.ErrDuplicateTool, source.Name, name))
					return
				}
				seen[name] = struct{}{}
				if !yield(executable, nil) {
					return
				}
			}
		}
	}
}

func (t ToolDiscoveryConfig) bind(source ToolSource, descriptor sdkmcp.Tool) (RemoteTool, error) {
	name := t.publicName(source.Name, descriptor.Name)
	snapshot, err := newDescriptorSnapshot(descriptor, name)
	if err != nil {
		return nil, fmt.Errorf("mcp: snapshot tool from source %q: %w", source.Name, err)
	}
	if t.EffectPolicy != nil {
		snapshot.definition.Effect = t.EffectPolicy(source.Name, snapshot.remoteName, cloneToolAnnotations(snapshot.toolAnnotations))
		if !snapshot.definition.Effect.Valid() {
			return nil, fmt.Errorf("mcp: invalid effect declaration for %q", name)
		}
	}
	return remoteTool{
		binding:           rand.Text(),
		session:           source.Session,
		descriptor:        snapshot,
		requestMeta:       t.RequestMeta,
		sourceName:        source.Name,
		concurrencyPolicy: t.ConcurrencyPolicy,
	}, nil
}
