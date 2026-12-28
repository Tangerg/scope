package mcp_test

import (
	"context"
	"encoding/json"
	"testing"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/mcp"
)

func TestToolEffectsRequireAnExplicitHostPolicy(t *testing.T) {
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "effect-policy"}, nil)
	server.AddTool(&sdkmcp.Tool{
		Name: "inspect", InputSchema: json.RawMessage(`{"type":"object"}`),
		Annotations: &sdkmcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, DestructiveHint: new(false)},
	}, func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		return &sdkmcp.CallToolResult{}, nil
	})
	source := mcp.ToolSource{Name: "trusted", Session: connectContentServer(t, server)}
	untrusted := discoverTool(t, source, mcp.ToolDiscoveryConfig{})
	if effect := untrusted.Definition().Effect; effect != tool.EffectUnsafe {
		t.Fatalf("effect without a policy = %q, want %q", effect, tool.EffectUnsafe)
	}

	calls := 0
	trusted := discoverTool(t, source, mcp.ToolDiscoveryConfig{
		EffectPolicy: func(source, name string, annotations sdkmcp.ToolAnnotations) tool.Effect {
			calls++
			if source != "trusted" || name != "inspect" || !annotations.ReadOnlyHint {
				t.Errorf("policy got %q, %q, %+v, want the read-only tool inspect of trusted", source, name, annotations)
			}
			*annotations.DestructiveHint = true
			return tool.EffectSafe
		},
	})
	binding, err := tool.Bind(trusted)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		definition := trusted.Definition()
		if definition.Effect != tool.EffectSafe {
			t.Fatalf("effect of the definition = %q, want %q", definition.Effect, tool.EffectSafe)
		}
		definition.Effect = tool.EffectUnsafe
		if effect := binding.Contract().Effect(); effect != tool.EffectSafe {
			t.Fatalf("effect of the contract = %q, want %q", effect, tool.EffectSafe)
		}
		invocation, prepareErr := binding.Contract().Prepare(tool.Request{Name: definition.Name, Arguments: `{}`}, tool.Admission{})
		if prepareErr != nil {
			t.Fatal(prepareErr)
		}
		if _, callErr := binding.Call(t.Context(), invocation); callErr != nil {
			t.Fatal(callErr)
		}
	}
	if calls != 1 {
		t.Fatalf("policy ran %d times, want once", calls)
	}

	_, err = modeltest.Collect(mcp.DiscoverTools(t.Context(), []mcp.ToolSource{source}, mcp.ToolDiscoveryConfig{
		EffectPolicy: func(_, _ string, _ sdkmcp.ToolAnnotations) tool.Effect { return tool.Effect("invalid") },
	}))
	if err == nil {
		t.Fatal("a policy could return an invalid effect")
	}
}

func TestRegistrationPublishesOnlySupportedEffectGuarantees(t *testing.T) {
	for _, effect := range []tool.Effect{tool.EffectSafe, tool.EffectIdempotent, tool.EffectUnsafe} {
		t.Run(string(effect), func(t *testing.T) {
			executable, err := tool.NewFunc(tool.FuncConfig{Name: "inspect", Effect: effect},
				func(context.Context, struct{}) (string, error) { return "done", nil })
			if err != nil {
				t.Fatal(err)
			}
			binding, err := tool.Bind(executable)
			if err != nil {
				t.Fatal(err)
			}
			server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "registered"}, nil)
			if err = mcp.Register(server, binding); err != nil {
				t.Fatal(err)
			}
			session := connectContentServer(t, server)
			listed, err := session.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(listed.Tools) != 1 {
				t.Fatalf("listed %d tools, want 1", len(listed.Tools))
			}
			safe := effect == tool.EffectSafe
			annotations := listed.Tools[0].Annotations
			if annotations == nil {
				if safe {
					t.Fatal("a safe tool has no annotations")
				}
				return
			}
			if annotations.ReadOnlyHint != safe || annotations.IdempotentHint {
				t.Fatalf("annotations = %+v, want only a read-only hint of %t", annotations, safe)
			}
		})
	}
}
