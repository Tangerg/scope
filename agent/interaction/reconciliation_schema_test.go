package interaction

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

type structuredRecoveryTool struct{ scriptTool }

func (s structuredRecoveryTool) Definition() tool.Definition {
	definition := s.scriptTool.Definition()
	definition.OutputSchema = jsonschema.MustParse(json.RawMessage(`{"type":"object","properties":{"id":{"type":"integer"}},"required":["id"],"additionalProperties":false}`))
	return definition
}

func TestRecoveryEnforcesTheBoundSuccessSchema(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	var calls atomic.Int32
	invalid := tool.Result{Output: tool.Output{Details: json.RawMessage(`{"id":"not-an-integer"}`)}}
	executable := structuredRecoveryTool{scriptTool: scriptTool{name: "write", direct: true, invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		calls.Add(1)
		return invalid, nil
	}}}
	program := compileTest(t, runtime, Config{Tools: toolSetTest(t, executable), Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return callResponse(requested("write", "call")), nil
	}))})
	handle := startInteraction(t, runtime, program)
	var request run.EffectRequest
	awaitInspection(t, runtime, handle.ID(), func(view run.TreeInspection) bool {
		process, _ := view.Process(handle.ID())
		if len(process.PendingEffects) == 1 && process.PendingEffects[0].Outcome.Status() == run.SettlementStatusUnknown {
			request = process.PendingEffects[0].Request
			return true
		}
		return false
	})
	settlement, err := SettleToolResult(program, request, invalid, ResultSucceeded)
	if !errors.Is(err, ErrInvalidProtocol) || !errors.Is(err, tool.ErrInvalidResult) || settlement.Valid() {
		t.Fatalf("invalid success acquired settlement authority: %v, %v", settlement, err)
	}
	for _, disposition := range []ResultDisposition{ResultFailed, ResultRejected} {
		failureSettlement, failureErr := SettleToolResult(program, request, tool.Result{Output: tool.NewTextOutput("public diagnostic")}, disposition)
		if failureErr != nil || !failureSettlement.Valid() {
			t.Fatalf("failure diagnostic acquired a success schema obligation: %v", failureErr)
		}
	}
	question := mustValue(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`{"private":"state"}`)))
	if pendingSettlement, pendingErr := SettleToolResult(program, request, tool.Result{InputRequest: &question}, ResultSucceeded); pendingErr != nil || !pendingSettlement.Valid() {
		t.Fatalf("an unfinished call acquired a success schema obligation: %v", pendingErr)
	}
	valid := tool.Result{Output: tool.Output{Details: json.RawMessage(`{"id":7}`)}}
	settlement = mustValue(SettleToolResult(program, request, valid, ResultSucceeded))
	if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), settlement); err != nil {
		t.Fatal(err)
	}
	output := awaitOutput(t, handle)
	if calls.Load() != 1 || len(output.DirectToolResults) != 1 || string(output.DirectToolResults[0].Output.Details) != `{"id":7}` {
		t.Fatal("recovery repeated the call or discarded its validated evidence")
	}
}

func TestRawResolutionCannotPublishSuccessOutsideTheBoundToolSchema(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	attempts := 0
	executable := structuredRecoveryTool{scriptTool{name: "write", direct: true, invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		attempts++
		return tool.Result{}, errors.New("receipt lost")
	}}}
	program := compileTest(t, runtime, Config{Tools: toolSetTest(t, executable), Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return callResponse(requested("write", "call")), nil
	}))})
	handle := startInteraction(t, runtime, program)
	var effect run.EffectID
	awaitInspection(t, runtime, handle.ID(), func(view run.TreeInspection) bool {
		process, _ := view.Process(handle.ID())
		if len(process.PendingEffects) != 1 || process.PendingEffects[0].Outcome.Status() != run.SettlementStatusUnknown {
			return false
		}
		effect = process.PendingEffects[0].Request.ID()
		return true
	})
	invalid := toolCallResult{Disposition: ResultSucceeded, Output: tool.Output{Details: json.RawMessage(`{"id":"wrong"}`)}}
	forged := mustValue(toolDispatchResult{Completion: &invalid}.settlement())
	if err := handle.ResolveUnknownEffect(t.Context(), effect, forged); !errors.Is(err, tool.ErrInvalidResult) {
		t.Fatalf("invalid success acquired a receipt: %v", err)
	}
	log := mustValue(runtime.History(t.Context(), handle.ID()))
	_, err := mustValue(NewHistoryProjector(program)).Project(historyWithOutcome(t, log, effect, forged))
	if !errors.Is(err, tool.ErrInvalidResult) {
		t.Errorf("history accepted an invalid successful result: %v", err)
	}
	correct := toolCallResult{Disposition: ResultSucceeded, Output: tool.Output{Details: json.RawMessage(`{"id":7}`)}}
	if err := handle.ResolveUnknownEffect(t.Context(), effect, mustValue(toolDispatchResult{Completion: &correct}.settlement())); err != nil {
		t.Fatal(err)
	}
	output := awaitOutput(t, handle)
	if len(output.DirectToolResults) != 1 || string(output.DirectToolResults[0].Output.Details) != `{"id":7}` || attempts != 1 {
		t.Fatalf("corrected output=%+v attempts=%d", output.DirectToolResults, attempts)
	}
}

func TestRestoreChecksBoundOutputsInPartialAndFlushedBatches(t *testing.T) {
	classify := func(tool.Invocation) (string, bool) { return "", true }
	for _, batch := range []struct {
		name   string
		tools  ToolSet
		active bool
	}{
		{"flushed", toolSetTest(t, structuredRecoveryTool{scriptTool{name: "checked"}}), false},
		{"partial", concurrentToolSetTest(t, 2, structuredRecoveryTool{scriptTool{name: "checked", classify: classify}}), true},
	} {
		t.Run(batch.name, func(t *testing.T) {
			definition := mustValue(newDefinition(Config{Name: "test.restore.outputs", Description: "Admit the declared output of every completed call.", Tools: batch.tools}))
			for _, test := range []struct {
				details string
				admit   bool
			}{{`{"id":7}`, true}, {`{"id":"wrong"}`, false}} {
				completed := toolCallResult{Disposition: ResultSucceeded, Output: tool.Output{Details: json.RawMessage(test.details)}}
				round := &toolCallRound{Response: callResponse(requested("checked", "first"), requested("checked", "second"))}
				first, second := testTurn(2).EffectID(0).Position(), testTurn(2).EffectID(1).Position()
				if batch.active {
					round.Batch = callBatch{Invocations: []callInvocation{{reference: first, progress: &completed}, {reference: second}}}
				} else {
					second = testTurn(3).EffectID(0).Position()
					round.Results = []toolCallResult{completed}
					round.Batch = callBatch{Invocations: []callInvocation{{reference: second}}}
				}
				checkpoint := executionState{WorkingContext: workingContext{Input: testInput()}, ModelCallCount: 1, ToolRound: round}
				_, err := definition.Restore(t.Context(), interactionPoint(checkpoint, second))
				if test.admit && err != nil || !test.admit && (!errors.Is(err, ErrInvalidExecutionState) || !errors.Is(err, tool.ErrInvalidResult)) {
					t.Errorf("details=%s admit=%v restore=%v", test.details, test.admit, err)
				}
			}
		})
	}
}
