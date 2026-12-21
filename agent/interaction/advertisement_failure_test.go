package interaction

import (
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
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
			log := mustValue(runtime.History(t.Context(), handle.ID()))
			rounds := mustValue(mustValue(NewHistoryProjector(program)).Project(log)).SettledResults()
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

// A Host may resolve a pending tool Effect with any settlement, so its
// advertisements are admitted when the settlement arrives, not when the round
// later closes.
func TestToolSettlementAdmitsOnlyBoundDeferredAdvertisements(t *testing.T) {
	tools := mustValue(NewToolSet(ToolSetConfig{
		Entries: []ToolEntry{{Tool: scriptTool{name: "write", discover: discoveryFromSearch}}, {Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred}},
	}))
	definition := mustValue(newDefinition(Config{Name: "test.settlement", Description: "Admit disclosures against the Tool bindings.", Tools: tools}))
	call := chat.ToolCall{ID: "call", Name: "write", Arguments: `{}`}
	for _, row := range []struct {
		name       string
		advertised []string
		admitted   bool
	}{
		{"bound deferred Tool", []string{"hidden"}, true},
		{"visible Tool", []string{"write"}, false},
		{"unbound Tool", []string{"missing"}, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			effect := testTurn(1).EffectID(0)
			invocation := &callInvocation{reference: effect.Position()}
			completion := &toolCallResult{Disposition: ResultSucceeded, Output: mustValue(tool.NewJSONOutput([]byte(`{"loaded":["hidden"]}`)))}
			if len(row.advertised) > 0 {
				completion.Discovery = &chat.ToolDiscoveryResult{Loaded: row.advertised}
			}
			outcome := mustValue(toolDispatchResult{Completion: completion}.settlement())
			failure, err := invocation.acceptToolSettlement(call, run.Completion{Effect: effect, Outcome: outcome}, definition)
			if row.admitted {
				if _, completed := invocation.progress.(*toolCallResult); failure != nil || err != nil || !completed {
					t.Fatalf("completed=%t failure=%v err=%v", completed, failure, err)
				}
				return
			}
			if !errors.Is(err, ErrInvalidProtocol) || invocation.progress != nil {
				t.Fatalf("admitted %v: err=%v", row.advertised, err)
			}
		})
	}
}

func TestOrdinaryToolCannotRevealDeferredToolsThroughRecovery(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	ordinary := struct{ tool.Tool }{scriptTool{name: "ordinary", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		return tool.Result{}, errors.New("receipt lost")
	}}}
	tools := mustValue(NewToolSet(ToolSetConfig{Entries: []ToolEntry{{Tool: ordinary}, {Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred}}}))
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
	forged := mustValue(toolDispatchResult{Completion: &toolCallResult{
		Disposition: ResultSucceeded, Output: result.Output, Discovery: &chat.ToolDiscoveryResult{Loaded: []string{"hidden"}},
	}}.settlement())
	if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), forged); !errors.Is(err, ErrInvalidProtocol) || modelCalls != 1 {
		t.Fatalf("forged settlement: %v, model calls=%d", err, modelCalls)
	}
	log := mustValue(runtime.History(t.Context(), handle.ID()))
	projector := mustValue(NewHistoryProjector(program))
	if _, err := projector.Project(historyWithOutcome(t, log, request.ID(), forged)); !errors.Is(err, ErrInvalidProtocol) {
		t.Errorf("history admitted the forged settlement: %v", err)
	}
	correct := mustValue(SettleToolResult(program, request, result, ResultSucceeded))
	if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), correct); err != nil {
		t.Fatal(err)
	}
	if got := awaitOutput(t, handle); got.ModelResponse.Text() != "done" || modelCalls != 2 {
		t.Fatal("correction did not resume the original tool call")
	}

}

func TestRestoreRequiresAReachableSourceForDeferredVisibility(t *testing.T) {
	plain := struct{ tool.Tool }{scriptTool{name: "ordinary"}}
	advertiser := scriptTool{name: "discovery", discover: discoveryFromSearch}
	for _, test := range []struct {
		name    string
		visible tool.Tool
		count   uint64
		paired  bool
		admit   bool
	}{
		{"missing originating call", advertiser, 0, false, false},
		{"only a deferred tool can advertise", plain, 2, true, false},
		{"visible advertiser after a round", advertiser, 2, true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			tools := mustValue(NewToolSet(ToolSetConfig{Entries: []ToolEntry{{Tool: test.visible}, {Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred}}}))
			def := mustValue(newDefinition(Config{Name: "test.visibility", Description: "Restore confirmed discoveries.", Tools: tools}))
			state := executionState{WorkingContext: workingContext{Input: testInput()}, ModelCallCount: test.count}
			var effects []run.EffectPosition
			if test.count > 0 {
				effects = []run.EffectPosition{testTurn(5).EffectID(0).Position()}
			}
			if _, err := def.Restore(t.Context(), runtest.RestorePoint(mustValue(state.snapshot()), testTurn(1).Process, effects...)); err != nil {
				t.Fatalf("base checkpoint: %v", err)
			}
			name := chat.SanitizeToolName(test.visible.Definition().Name)
			if test.paired {
				state.WorkingContext.Messages = append(state.WorkingContext.Messages, chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "search", Name: name, Arguments: "{}"})))
			}
			state.WorkingContext.Messages = append(state.WorkingContext.Messages, chat.NewToolMessage(chat.ToolResult{
				ID: "search", Name: name, Output: mustValue(tool.NewJSONOutput([]byte(`{"loaded":["hidden"]}`))), Discovery: &chat.ToolDiscoveryResult{Loaded: []string{"hidden"}},
			}))
			_, err := def.Restore(t.Context(), runtest.RestorePoint(mustValue(state.snapshot()), testTurn(1).Process, effects...))
			if (err == nil) != test.admit || err != nil && !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("restore: %v", err)
			}
			if test.admit {
				last := &state.WorkingContext.Messages[len(state.WorkingContext.Messages)-1]
				result := last.Parts[0].ToolResult
				saved := result.Discovery
				result.Discovery = nil
				if _, err := def.Restore(t.Context(), runtest.RestorePoint(mustValue(state.snapshot()), testTurn(1).Process, effects...)); !errors.Is(err, ErrInvalidExecutionState) {
					t.Fatalf("restored tool output with its disclosure removed: %v", err)
				}
				result.Discovery = saved
				last.Parts[0].ToolResult.Output = mustValue(tool.NewJSONOutput([]byte(`{"loaded":[]}`)))
				if _, err := def.Restore(t.Context(), runtest.RestorePoint(mustValue(state.snapshot()), testTurn(1).Process, effects...)); !errors.Is(err, ErrInvalidExecutionState) {
					t.Fatalf("restored disclosure without supporting output: %v", err)
				}
			}
		})
	}
}
