package mcp

import (
	"context"
	"crypto/rand"
	"fmt"
	"iter"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/httpguard"
)

type ToolSource struct {
	Name string

	// Discovered tools borrow this initialized session. The caller must keep it
	// open for their calls and remains responsible for closing it.
	Session *sdkmcp.ClientSession
}

// Schedulers may rerun this callback during durable recovery and retain it
// beyond RPC sessions. It must be deterministic, side-effect-free, safe for
// concurrent use, and free of Tool, session, or execution-backend captures.
// Annotations are isolated and the invocation is schema-validated. Results follow
// [github.com/Tangerg/scope/agent/interaction.ConcurrentTool]; direct
// Tool.Call invocations remain the host's responsibility.
type ToolConcurrencyPolicy func(
	sourceName, remoteName string,
	annotations sdkmcp.ToolAnnotations,
	invocation toolcontract.Invocation,
) (key string, concurrent bool)

// The Host owns collision resolution across independent server catalogs.
type PublicToolNameFunc func(sourceName, remoteName string) string

// ToolEffectPolicy establishes a host-trusted replay contract. MCP annotations
// alone are untrusted hints; IdempotentHint is not durable key deduplication.
// This callback runs once during discovery and must not depend on mutable state.
type ToolEffectPolicy func(sourceName, remoteName string, annotations sdkmcp.ToolAnnotations) toolcontract.Effect

type ToolDiscoveryConfig struct {
	EffectPolicy ToolEffectPolicy
	// Each source and remote name is a separate escaped path segment. An
	// explicit override must remain unique; model aliasing belongs to the
	// binding that exposes this tool to a particular model.
	PublicName PublicToolNameFunc

	// If nil, no additional request metadata is forwarded to tool calls.
	RequestMeta RequestMetaFunc

	// If nil, tools provide no overlap declaration; this does not serialize calls.
	// Protocol descriptors cannot establish resource conflicts for the host.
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

// DiscoverTools yields tools in source and page order and stops on the first
// error or when the consumer stops. A later error can invalidate the catalog.
// Consumers requiring a complete catalog should publish only after exhaustion.
func DiscoverTools(ctx context.Context, sources []ToolSource, config ToolDiscoveryConfig) iter.Seq2[RemoteTool, error] {
	return func(yield func(RemoteTool, error) bool) {
		seen := make(map[string]struct{})
		for index, source := range sources {
			if source.Session == nil {
				yield(nil, fmt.Errorf("mcp: tool source %d %q: %w", index, source.Name, ErrNilSession))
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
					yield(nil, fmt.Errorf("mcp: duplicate tool name %q after public naming", name))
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
