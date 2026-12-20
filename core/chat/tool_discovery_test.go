package chat_test

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func deferredRequest() *chat.Request {
	return &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("Read a report"))},
		Discovery: &chat.ToolDiscovery{
			Mode: chat.ToolDiscoveryHosted,
			Deferred: []tool.Definition{
				{Name: "billing_lookup", InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))},
				{Name: "shipping_lookup", InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))},
			},
			Groups: []chat.ToolGroup{
				{Name: "billing", Description: "Billing records", Tools: []string{"billing_lookup"}, Aliases: map[string]string{"billing_lookup": "lookup"}},
				{Name: "shipping", Description: "Shipping records", Tools: []string{"shipping_lookup"}, Aliases: map[string]string{"shipping_lookup": "lookup"}},
			},
		}}
}

func TestDiscoveryAndRequestAdmitOneCatalog(t *testing.T) {
	valid := validToolDefinition()
	badName := valid
	badName.Name = "bad.name"
	for _, eager := range [][]tool.Definition{
		{valid, valid}, {badName}, {{Name: "no_schema"}},
		deferredRequest().Discovery.Deferred[:1],
	} {
		request := deferredRequest()
		request.Tools = eager
		_, encodeErr := jsonv2.Marshal(request)
		for _, err := range []error{request.Discovery.ValidateFor(eager), request.Validate(), encodeErr} {
			if !errors.Is(err, chat.ErrInvalidRequest) {
				t.Errorf("eager tool %q = %v, want invalid request", eager[0].Name, err)
			}
		}
	}
}

func TestDiscoveryCatalogValidatesNamespaceAndLoading(t *testing.T) {
	base := deferredRequest()
	wire, err := jsonv2.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	var decoded chat.Request
	if err := jsonv2.Unmarshal(wire, &decoded); err != nil {
		t.Fatal(err)
	}
	clone := base.Clone()
	clone.Discovery.Groups[0].Aliases["billing_lookup"] = "changed"
	clone.Discovery.Groups[0].Tools[0] = "changed"
	if decoded.Discovery.Groups[0].Aliases["billing_lookup"] != "lookup" || base.Discovery.Groups[0].Tools[0] != "billing_lookup" {
		t.Fatal("clone or wire round trip did not preserve the frozen directory")
	}
	for _, change := range []func(*chat.Request){
		func(r *chat.Request) { r.Discovery.Mode = "unknown" },
		func(r *chat.Request) { r.Discovery.Mode = chat.ToolDiscoveryClient },
		func(r *chat.Request) { r.Discovery.Deferred = nil },
		func(r *chat.Request) {
			r.Discovery.Groups = nil
			r.Discovery.Deferred[0].Name = chat.ToolSearchName
		},
		func(r *chat.Request) { r.Discovery.Deferred[0].Name = "*" },
		func(r *chat.Request) {
			r.Discovery.Deferred[0].InputSchema = jsonschema.MustParse([]byte(`{"type":"array"}`))
		},
		func(r *chat.Request) { r.Discovery.Deferred[0] = r.Discovery.Deferred[1] },
		func(r *chat.Request) { r.Tools = r.Discovery.Deferred[:1] },
		func(r *chat.Request) { r.Discovery.Groups[0].Name = "?" },
		func(r *chat.Request) { r.Discovery.Groups[0].Description = "" },
		func(r *chat.Request) { r.Discovery.Groups[0].Name = r.Discovery.Groups[1].Name },
		func(r *chat.Request) { r.Discovery.Groups[0].Aliases["invented"] = "name" },
		func(r *chat.Request) { r.Discovery.Groups[0].Aliases["billing_lookup"] = "bad name" },
		func(r *chat.Request) {
			r.Discovery.Groups = r.Discovery.Groups[:1]
			r.Discovery.Groups[0].Tools = []string{"billing_lookup", "shipping_lookup"}
			r.Discovery.Groups[0].Aliases["shipping_lookup"] = "lookup"
		},
		func(r *chat.Request) {
			r.Discovery.Groups[1].Tools = []string{"billing_lookup"}
			r.Discovery.Groups[1].Aliases = nil
		},
		func(r *chat.Request) {
			r.ToolChoice = &chat.ToolChoice{Mode: chat.ToolChoiceNamed, Name: "billing_lookup"}
		},
	} {
		request := base.Clone()
		change(request)
		if err := request.Validate(); err == nil {
			t.Fatalf("invalid request accepted: %+v", request.Discovery)
		}
	}
	client := base.Clone()
	client.Discovery.Mode = chat.ToolDiscoveryClient
	client.Tools = []tool.Definition{{Name: chat.ToolSearchName, InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))}}
	if err := client.Validate(); err != nil {
		t.Fatal(err)
	}
	client.Discovery.Groups[0].Tools = append(client.Discovery.Groups[0].Tools, chat.ToolSearchName)
	if err := client.Validate(); err == nil {
		t.Fatal("accepted a namespaced search authority")
	}
}

func TestDiscoveryItemsHaveAnOrderedCompletedResponse(t *testing.T) {
	call := chat.ToolDiscoveryItem{Provider: "fixture", Kind: chat.ToolDiscoveryCall, Wire: []byte(`{"type":"search"}`)}
	result := chat.ToolDiscoveryItem{Provider: "fixture", Kind: chat.ToolDiscoveryOutput, Wire: []byte(`{"type":"result"}`),
		ToolDiscoveryResult: chat.ToolDiscoveryResult{Loaded: []string{"billing_lookup"}}}
	for _, edit := range []func(*chat.ToolDiscoveryItem){
		func(item *chat.ToolDiscoveryItem) { item.Provider = "" },
		func(item *chat.ToolDiscoveryItem) { item.Kind = "" },
		func(item *chat.ToolDiscoveryItem) { item.Wire = []byte(`[]`) },
		func(item *chat.ToolDiscoveryItem) { item.Kind = chat.ToolDiscoveryCall },
		func(item *chat.ToolDiscoveryItem) { item.IsError = true },
		func(item *chat.ToolDiscoveryItem) { item.Loaded = []string{"bad name"} },
		func(item *chat.ToolDiscoveryItem) { item.Loaded = []string{"lookup", "lookup"} },
	} {
		item := result.Clone()
		edit(item)
		if err := item.Validate(); !errors.Is(err, chat.ErrInvalidPart) {
			t.Fatalf("accepted invalid discovery item %+v: %v", item, err)
		}
	}
	var accumulator chat.ResponseAccumulator
	first, second := chat.NewToolDiscoveryDelta(call), chat.NewToolDiscoveryDelta(result)
	second.Index = 1
	if err := accumulator.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{first, second}, FinishReason: chat.FinishReasonStop}); err != nil {
		t.Fatal(err)
	}
	response, err := accumulator.Response()
	if err != nil {
		t.Fatal(err)
	}
	parts := response.Message.Parts
	if len(parts) != 2 || parts[0].Discovery.Kind != chat.ToolDiscoveryCall || !slices.Equal(parts[1].Discovery.Loaded, result.Loaded) {
		t.Fatalf("unexpected parts: %+v", parts)
	}
	result.Loaded[0] = "different"
	if parts[1].Discovery.Loaded[0] != "billing_lookup" {
		t.Fatal("aggregator retained caller-owned discovery data")
	}
}

func TestContextReplayAllowsWholePortableTurnsAndProtectsNativeItems(t *testing.T) {
	user := chat.NewUserMessage(chat.NewTextPart("Look up the invoice"))
	next := chat.NewUserMessage(chat.NewTextPart("Thank you"))
	call := chat.NewToolCallPart(chat.ToolCall{ID: "call", Name: "read", Arguments: "{}"})
	proposal := chat.NewAssistantMessage(call)
	answer := chat.NewToolMessage(chat.ToolResult{ID: "call", Name: "read", Output: tool.NewTextOutput("result")})
	old := []chat.Message{user, proposal, answer, next}
	if err := chat.ValidateContextReplacement(old, []chat.Message{next}, false); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]chat.Message{
		{user, proposal}, {user, answer}, {user, proposal, next},
		{user, chat.NewAssistantMessage(call, call), answer},
		{user, proposal, chat.NewToolMessage(chat.ToolResult{ID: "call", Name: "wrong", Output: tool.NewTextOutput("changed")})},
	} {
		if err := chat.ValidateContextReplacement(old, bad, false); !errors.Is(err, chat.ErrContextReplay) {
			t.Fatalf("admitted unsafe replacement: %+v, %v", bad, err)
		}
	}
	reduced := []chat.Message{user, proposal, chat.NewToolMessage(chat.ToolResult{ID: "call", Name: "read", Output: tool.NewTextOutput("see earlier report")}), next}
	if err := chat.ValidateContextReplacement(old, reduced, false); err != nil {
		t.Fatalf("ordinary output rendering changed replay: %v", err)
	}
	native := chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{Provider: "test", Kind: chat.ToolDiscoveryOutput, Wire: []byte(`{"type":"result"}`),
		ToolDiscoveryResult: chat.ToolDiscoveryResult{Loaded: []string{"read"}}})
	old[1] = chat.NewAssistantMessage(native, call)
	if err := chat.ValidateContextReplacement(old, old, true); err != nil {
		t.Fatal(err)
	}
	if err := chat.ValidateContextReplacement(old, []chat.Message{next}, true); !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("dropped native replay, error %v", err)
	}
}

func TestContextReplacementKeepsResultsWithTheirOriginalCall(t *testing.T) {
	proposal := func(arguments string) chat.Message {
		return chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "0", Name: "lookup", Arguments: arguments}))
	}
	first := proposal(`{"record":"first"}`)
	second := proposal(`{"record":"second"}`)
	success := chat.NewToolMessage(chat.ToolResult{ID: "0", Name: "lookup", Output: tool.NewTextOutput("found")})
	for _, name := range []string{"portable result", "native result"} {
		t.Run(name, func(t *testing.T) {
			failure := chat.NewToolMessage(chat.ToolResult{ID: "0", Name: "lookup", IsError: true, Output: tool.NewTextOutput("missing")})
			if name == "native result" {
				if err := failure.Metadata.Set("provider/receipt", "second"); err != nil {
					t.Fatal(err)
				}
			}
			history := []chat.Message{first, success, second, failure}
			if err := chat.ValidateContextReplacement(history, history[2:], false); err != nil {
				t.Fatalf("dropping the complete first exchange: %v", err)
			}
			if err := chat.ValidateContextReplacement(history, []chat.Message{first, failure}, false); !errors.Is(err, chat.ErrContextReplay) {
				t.Fatalf("first call borrowed the second call's failure: %v", err)
			}
		})
	}
}

func TestContextReplacementPreservesOpaqueReplayWithItsMessage(t *testing.T) {
	signed := chat.NewTextPart("issued answer")
	if err := signed.Metadata.Set("provider/part_state", map[string]string{"signature": "issued"}); err != nil {
		t.Fatal(err)
	}
	native := chat.NewAssistantMessage()
	if err := native.Metadata.Set("provider/server_tools", []string{"search"}); err != nil {
		t.Fatal(err)
	}
	call := chat.NewToolCallPart(chat.ToolCall{ID: "c", Name: "read", Arguments: "{}"})
	answer := chat.NewToolMessage(chat.ToolResult{ID: "c", Name: "read", Output: tool.NewTextOutput("original")})
	history := []chat.Message{native, chat.NewAssistantMessage(signed, call), answer}
	if err := chat.ValidateContextReplacement(history, history, false); err != nil {
		t.Fatal(err)
	}
	reduced := chat.NewToolMessage(chat.ToolResult{ID: "c", Name: "read", Output: tool.NewTextOutput("short")})
	for name, replacement := range map[string][]chat.Message{
		"removed server action": history[1:],
		"dropped signature":     {native, chat.NewAssistantMessage(chat.NewTextPart(signed.Text), call), answer},
		"detached call":         {native, chat.NewAssistantMessage(signed), chat.NewAssistantMessage(call), answer},
		"changed result":        {native, history[1], reduced},
		"forged server action":  {native, native, history[1], answer},
	} {
		if err := chat.ValidateContextReplacement(history, replacement, false); !errors.Is(err, chat.ErrContextReplay) {
			t.Errorf("%s produced %v", name, err)
		}
	}
}

type tokenCounter func(context.Context, *chat.Request) (int64, error)

func (t tokenCounter) CountInputTokens(ctx context.Context, r *chat.Request) (int64, error) {
	return t(ctx, r)
}

func TestRequestBudgetCountsFullShapeAndReportsProviderErrors(t *testing.T) {
	request := deferredRequest()
	failure := errors.New("could not count provider input")
	for _, trial := range []struct {
		count      int64
		counterErr error
		output     *int64
		want       error
	}{
		{count: 50}, {count: 51, want: chat.ErrContextLimit}, {count: -1, want: chat.ErrInvalidResponse},
		{counterErr: failure, want: failure}, {output: new(int64(95)), want: chat.ErrContextLimit},
		{count: 40, output: new(int64(60)), want: chat.ErrContextLimit},
	} {
		request.Options.MaxOutputTokens = trial.output
		budget, err := chat.NewRequestBudget(chat.RequestBudgetConfig{ContextTokens: 70, OutputReserve: 20, Counter: tokenCounter(func(_ context.Context, r *chat.Request) (int64, error) {
			if len(r.Discovery.Deferred) != 2 {
				t.Fatal("token counter lost the deferred definitions")
			}
			return trial.count, trial.counterErr
		})})
		if err != nil {
			t.Fatal(err)
		}
		limit, err := budget.Check(t.Context(), request)
		if errors.Is(trial.want, chat.ErrContextLimit) {
			if limit == nil || err != nil || !errors.Is(limit, chat.ErrContextLimit) {
				t.Fatalf("case %+v, limit=%v err=%v", trial, limit, err)
			}
		} else if limit != nil || !errors.Is(err, trial.want) {
			t.Fatalf("case %+v, limit=%v err=%v", trial, limit, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if limit, err = budget.Check(ctx, request); limit != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled count: %v", err)
		}
	}
	if _, err := chat.NewRequestBudget(chat.RequestBudgetConfig{}); !errors.Is(err, chat.ErrInvalidOptions) {
		t.Fatal(err)
	}
	if limit, err := (chat.RequestBudget{}).Check(t.Context(), request); limit != nil || !errors.Is(err, chat.ErrInvalidOptions) {
		t.Fatal(err)
	}
}

func TestToolDiscoveryProjectionDistinguishesAnEmptySearchFromNoSearch(t *testing.T) {
	var missing *chat.ToolDiscoveryResult
	empty := &chat.ToolDiscoveryResult{}
	if missing.SameDisclosure(empty) || empty.SameDisclosure(missing) || !missing.SameDisclosure(nil) || !empty.SameDisclosure(&chat.ToolDiscoveryResult{Loaded: []string{}}) {
		t.Fatal("lost the distinction between no disclosure and an empty search")
	}
	original := chat.ToolDiscoveryItem{Provider: "test", Kind: chat.ToolDiscoveryOutput, ToolDiscoveryResult: chat.ToolDiscoveryResult{Loaded: []string{"read", "write"}}}
	projected := original.Clone()
	projected.Wire = []byte(`{"native":true}`)
	if !projected.SameProjection(original) {
		t.Fatal("wire bytes changed the portable projection")
	}
	for _, change := range []func(*chat.ToolDiscoveryItem){
		func(item *chat.ToolDiscoveryItem) { item.Provider = "other" },
		func(item *chat.ToolDiscoveryItem) { item.Kind = chat.ToolDiscoveryCall },
		func(item *chat.ToolDiscoveryItem) { item.IsError = true },
		func(item *chat.ToolDiscoveryItem) { slices.Reverse(item.Loaded) },
	} {
		edited := original.Clone()
		change(edited)
		if edited.SameProjection(original) {
			t.Errorf("accepted changed projection: %+v", edited)
		}
	}
}

func TestBudgetDoesNotPublishACanceledMeasurement(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	request := deferredRequest()
	budget, err := chat.NewRequestBudget(chat.RequestBudgetConfig{
		ContextTokens: 3, OutputReserve: 1, Counter: tokenCounter(func(_ context.Context, req *chat.Request) (int64, error) {
			req.Discovery.Deferred[0].Name = "changed"
			cancel()
			return 10, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if limit, checkErr := budget.Check(ctx, request); limit != nil || !errors.Is(checkErr, context.Canceled) {
		t.Fatalf("canceled measurement produced %v, %v", limit, checkErr)
	}
	if request.Discovery.Deferred[0].Name == "changed" {
		t.Fatal("counter changed the original request")
	}
}
