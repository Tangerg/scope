package interaction

import (
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestAdvertisementDefectPreservesCompletedExternalWork(t *testing.T) {
	for _, row := range []struct {
		name     string
		discover func(tool.Output) (*chat.ToolDiscoveryResult, error)
	}{
		{"unbound declaration", func(tool.Output) (*chat.ToolDiscoveryResult, error) {
			return &chat.ToolDiscoveryResult{Loaded: []string{"missing"}}, nil
		}},
		{"visible tool is not deferred", func(tool.Output) (*chat.ToolDiscoveryResult, error) {
			return &chat.ToolDiscoveryResult{Loaded: []string{"write"}}, nil
		}},
		{"callback failure", func(tool.Output) (*chat.ToolDiscoveryResult, error) {
			return nil, errors.New("invalid declaration")
		}},
		{"callback panic", func(tool.Output) (*chat.ToolDiscoveryResult, error) { panic("invalid declaration") }},
	} {
		t.Run(row.name, func(t *testing.T) {
			store := run.NewMemoryStore()
			runtime := conformancetest.Runtime(t, run.Config{Store: store})
			calls := 0
			tools := toolSetTest(t, scriptTool{name: "write", discover: row.discover, invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
				calls++
				return tool.Result{Output: tool.NewTextOutput("committed write")}, nil
			}})
			program := compileTest(t, runtime, Config{Tools: tools, Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
				return callResponse(requested("write", "write-once")), nil
			}))})
			handle := startInteraction(t, runtime, program)
			result, err := handle.Await(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			failure, ok := result.Termination().Failure()
			if !ok || failure.Classification() != FailureToolAdvertisementInvalid || calls != 1 {
				t.Fatalf("termination=%+v calls=%d", result.Termination(), calls)
			}
			log := must(runtime.History(t.Context(), handle.ID()))
			rounds := must(ProjectHistory(log, program.Ref())).SettledResults()
			if len(rounds) != 1 || !rounds[0].Complete() || rounds[0].Entries()[0].Disposition != ResultSucceeded {
				t.Fatal("successful external result retracted by declaration defect")
			}
			for _, entry := range log.Entries {
				if settled, ok := entry.Record.(run.EffectSettled); ok && settled.Outcome.Status() == run.SettlementStatusUnknown {
					t.Fatal("local declaration defect created external uncertainty")
				}
			}
			recovered := conformancetest.Runtime(t, run.Config{Store: store})
			restored, err := recovered.Recover(t.Context(), program, handle.ID())
			if err != nil {
				t.Fatal(err)
			}
			replayed, err := restored.Await(t.Context())
			if err != nil || replayed.Termination().Status() != run.StatusFailed || calls != 1 {
				t.Fatal("recovery repeated completed external work", err)
			}
		})
	}
}

func TestAResolutionDisclosesExactlyWhatItsOutputProjects(t *testing.T) {
	tools := must(NewToolSet(ToolSetConfig{
		Entries: []ToolEntry{{Tool: scriptTool{name: "find", discover: discoveryFromSearch}}, {Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred}},
	}))
	d := must(newDefinition(Config{Name: "test.resolution", Description: "Admit disclosures against the Tool bindings.", Tools: tools}))
	effect := must(toolDispatch{ToolCallIntent: ToolCallIntent{ModelCallSequence: 1, Call: requested("find", "call")}}.effect(d.tools))
	output := must(tool.NewJSONOutput([]byte(`{"loaded":["hidden"]}`)))
	disclosing := func(names ...string) *chat.ToolDiscoveryResult { return &chat.ToolDiscoveryResult{Loaded: names} }
	for _, row := range []struct {
		name     string
		resolved toolDispatchResult
		admitted bool
	}{
		{"the projected disclosure", toolDispatchResult{Completion: &toolCallResult{Discovery: disclosing("hidden")}}, true},
		{"no disclosure", toolDispatchResult{Completion: &toolCallResult{}}, false},
		{"a visible Tool", toolDispatchResult{Completion: &toolCallResult{Discovery: disclosing("find")}}, false},
		{"an unbound Tool", toolDispatchResult{Completion: &toolCallResult{Discovery: disclosing("hidden", "missing")}}, false},
		{"a projection failure", toolDispatchResult{Completion: &toolCallResult{}, AdvertisementFailure: "projection failed"}, false},
	} {
		row.resolved.Completion.Disposition, row.resolved.Completion.Output = ResultSucceeded, output
		err := d.ValidateResolution(effect, nil, run.Settlement{}, must(row.resolved.settlement()))
		if (err == nil) != row.admitted || err != nil && !errors.Is(err, ErrInvalidProtocol) {
			t.Errorf("%s: %v", row.name, err)
		}
	}
}

func TestOrdinaryToolCannotRevealDeferredToolsThroughRecovery(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	ordinary := struct{ tool.Tool }{scriptTool{name: "ordinary", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		return tool.Result{}, errors.New("receipt lost")
	}}}
	tools := must(NewToolSet(ToolSetConfig{Entries: []ToolEntry{{Tool: ordinary}, {Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred}}}))
	modelCalls := 0
	model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		modelCalls++
		if modelCalls == 1 {
			return callResponse(requested("ordinary", "call")), nil
		}
		for _, definition := range request.Tools {
			if definition.Name == "hidden" {
				t.Error("ordinary tool changed model visibility")
			}
		}
		return finalResponse("done"), nil
	})
	program := compileTest(t, runtime, Config{Model: CallModel(model), Tools: tools})
	handle := startInteraction(t, runtime, program)
	var request run.EffectRequest
	awaitInspection(t, runtime, handle.ID(), func(view run.TreeInspection) bool {
		process, _ := view.Process(handle.ID())
		if len(process.PendingEffects) != 1 || process.PendingEffects[0].Outcome.Status() != run.SettlementStatusUnknown {
			return false
		}
		request = process.PendingEffects[0].Request
		return true
	})
	result := tool.Result{Output: tool.NewTextOutput("recovered")}
	forged := must(toolDispatchResult{Completion: &toolCallResult{
		Disposition: ResultSucceeded, Output: result.Output, Discovery: &chat.ToolDiscoveryResult{Loaded: []string{"hidden"}},
	}}.settlement())
	if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), forged); !errors.Is(err, ErrInvalidProtocol) || modelCalls != 1 {
		t.Fatalf("forged settlement: %v, model calls=%d", err, modelCalls)
	}
	correct := must(SettleToolResult(program, request, result, ResultSucceeded))
	if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), correct); err != nil {
		t.Fatal(err)
	}
	if got := awaitOutput(t, handle); got.ModelResponse.Text() != "done" || modelCalls != 2 {
		t.Fatal("correction did not resume the original tool call")
	}
}
