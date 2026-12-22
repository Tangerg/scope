package interaction

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestOutputRequiresOneCompleteSuccessfulSemanticVariant(t *testing.T) {
	result := chat.ToolResult{ID: "call", Name: "echo", Output: tool.NewTextOutput("done")}
	for _, output := range []Output{
		{},
		{ModelCalls: 1},
		{ModelCalls: 1, ModelResponse: finalResponse("done"), DirectToolResults: []chat.ToolResult{result}},
		{ModelCalls: 1, ModelResponse: &chat.Response{}},
		{ModelCalls: 1, ModelResponse: &chat.Response{FinishReason: chat.FinishReasonStop}},
		{ModelCalls: 1, ModelResponse: callResponse(requested("echo", "call"))},
		{ModelCalls: 1, DirectToolResults: []chat.ToolResult{{Name: "echo", Output: result.Output}}},
		{ModelCalls: 1, DirectToolResults: []chat.ToolResult{{ID: "call", Name: "echo", Output: result.Output, IsError: true}}},
		{ModelCalls: 1, DirectToolResults: []chat.ToolResult{result, result}},
	} {
		if err := output.Validate(); !errors.Is(err, ErrInvalidOutput) {
			t.Fatal("unfinished, ambiguous, or failed evidence became a final output", err)
		}
	}
	for _, output := range []Output{{ModelCalls: 1, ModelResponse: finalResponse("done")}, {ModelCalls: 1, DirectToolResults: []chat.ToolResult{result}}} {
		if err := output.Validate(); err != nil {
			t.Fatal("complete evidence was rejected", err)
		}
	}
}

func TestDirectResultCannotAcquireAnOutputDuringReplay(t *testing.T) {
	missing := must(run.ParsePayload([]byte(`{"model_calls":1,"direct_tool_results":[{"id":"call","name":"echo"}]}`)))
	if _, err := missing.Decode[Output](); !errors.Is(err, run.ErrInvalidPayload) || !errors.Is(err, chat.ErrInvalidToolResult) {
		t.Fatalf("missing tool output during replay = %v", err)
	}
	empty := must(run.ParsePayload([]byte(`{"model_calls":1,"direct_tool_results":[{"id":"call","name":"echo","output":{}}]}`)))
	output := must(empty.Decode[Output]())
	if err := output.Validate(); err != nil {
		t.Fatal(err)
	}
	if restored := must(run.EncodePayload(output)); !restored.Equal(empty) {
		t.Fatalf("empty output changed during replay: %s", restored.JSON())
	}
}

func TestDefinitionStartRejectsNonProtocolInput(t *testing.T) {
	definition := must(newDefinition(Config{Name: "test.start.contract", Description: "Reject malformed interaction input."}))
	for _, raw := range []string{`null`, `[]`, `42`, `{}`, `{"messages":[]}`, `{"messages":[{"role":"user","parts":[{"kind":"text","text":"work"}]}],"unknown":true}`} {
		if execution, err := definition.Start(must(run.ParsePayload([]byte(raw)))); !errors.Is(err, ErrInvalidInput) || execution != nil {
			t.Fatal("input without the current interaction contract was admitted", raw, err)
		}
	}
}

func TestExternalGuidanceAndDispatcherOutcomesHaveDisjointAdmission(t *testing.T) {
	guidance := steer(t, "guidance")
	outcome := must(run.NewSettlement(run.SettlementStatusSucceeded, guidance.Payload()))
	if _, err := DecodeModelSettlement(outcome); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatal("external guidance became a model outcome", err)
	}
	if _, err := DecodeToolSettlement(requested("echo", "call"), outcome); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatal("external guidance became a tool outcome", err)
	}
	definition := must(newDefinition(Config{Name: "test.guidance", Description: "Admit only unaddressed external guidance."}))
	for _, signal := range []run.Signal{
		must(run.NewSignal(run.SignalConfig{ID: guidance.ID(), Payload: must(run.ParsePayload([]byte(`{"steer":{"messages":[]}}`)))})),
		must(run.NewSignal(run.SignalConfig{ID: guidance.ID(), Wait: must(run.ParseWaitKey("question")), Payload: guidance.Payload()})),
	} {
		execution := must(definition.Start(must(run.EncodePayload(testInput()))))
		advance(t, execution, 1)
		turn := testTurn(2)
		turn.Messages = must(run.NewInbox(signal))
		if transition, err := execution.Step(t.Context(), turn); !errors.Is(err, ErrInvalidSteer) || transition.Valid() {
			t.Fatal("invalid external guidance changed the pending model operation", err)
		}
	}
}

func pendingToolExecution(t *testing.T, definition *definition) (run.Execution, run.EffectID) {
	t.Helper()
	execution := must(definition.Start(must(run.EncodePayload(testInput()))))
	advance(t, execution, 1)
	transition := advance(t, execution, 2, run.Completion{Effect: testTurn(1).EffectID(0), Outcome: must((resultEnvelope{ModelResult: callResponse(requested("echo", "call"))}).settlement())})
	if transition.EffectCount() != 1 {
		t.Fatal("fixture did not establish a direct tool obligation")
	}
	return execution, testTurn(2).EffectID(0)
}

func TestToolMessagesCannotChangeAnUnrelatedObligation(t *testing.T) {
	tools := toolSetTest(t, scriptTool{name: "echo"})
	definition := must(newDefinition(Config{Name: "test.tool.messages", Description: "Accept only the exact tool obligation.", Tools: tools}))
	question := must(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	questionOutcome := must((toolDispatchResult{InputRequest: &question}).settlement())
	wrongOutcome := must((resultEnvelope{ModelResult: finalResponse("another operation")}).settlement())
	for _, row := range []struct {
		name     string
		question bool
		message  func(run.EffectID, run.WaitKey) run.Message
		failure  error
	}{
		{"foreign completion", false, func(_ run.EffectID, _ run.WaitKey) run.Message {
			return run.Completion{Effect: testTurn(100).EffectID(0), Outcome: questionOutcome}
		}, ErrInvalidProtocol},
		{"wrong operation", false, func(effect run.EffectID, _ run.WaitKey) run.Message {
			return run.Completion{Effect: effect, Outcome: wrongOutcome}
		}, ErrInvalidProtocol},
		{"malformed completion", false, func(effect run.EffectID, _ run.WaitKey) run.Message {
			return run.Completion{Effect: effect, Outcome: must(run.NewSettlement(run.SettlementStatusSucceeded, must(run.ParsePayload([]byte(`{}`)))))}
		}, ErrInvalidProtocol},
		{"unrequested child exit", false, func(_ run.EffectID, _ run.WaitKey) run.Message {
			return foreignExit()
		}, ErrInvalidProtocol},
		{"tool result masquerading as steering", false, func(_ run.EffectID, _ run.WaitKey) run.Message {
			return must(run.NewSignal(run.SignalConfig{ID: must(run.ParseSignalID("forged")), Payload: must(run.ParsePayload(questionOutcome.Payload().JSON()))}))
		}, ErrInvalidSteer},
		{"unrequested answer", false, func(_ run.EffectID, _ run.WaitKey) run.Message {
			return must(run.NewSignal(run.SignalConfig{ID: must(run.ParseSignalID("answer")), Wait: must(run.ParseWaitKey("other")), Payload: must(run.EncodePayload(true))}))
		}, ErrInvalidProtocol},
		{"wrong question", true, func(_ run.EffectID, _ run.WaitKey) run.Message {
			return must(run.NewSignal(run.SignalConfig{ID: must(run.ParseSignalID("answer")), Wait: must(run.ParseWaitKey("other")), Payload: must(run.EncodePayload(true))}))
		}, ErrInvalidProtocol},
		{"wrong answer type", true, func(_ run.EffectID, wait run.WaitKey) run.Message {
			return must(run.NewSignal(run.SignalConfig{ID: must(run.ParseSignalID("answer")), Wait: wait, Payload: must(run.EncodePayload("not a boolean"))}))
		}, ErrInvalidProtocol},
		{"completed effect reused while waiting", true, func(effect run.EffectID, _ run.WaitKey) run.Message {
			return run.Completion{Effect: effect, Outcome: questionOutcome}
		}, ErrInvalidProtocol},
	} {
		t.Run(row.name, func(t *testing.T) {
			execution, effect := pendingToolExecution(t, definition)
			var key run.WaitKey
			if row.question {
				transition := advance(t, execution, 3, run.Completion{Effect: effect, Outcome: questionOutcome})
				key = transition.Waits()[0].Key
			}
			before := must(execution.Snapshot())
			turn := testTurn(4)
			turn.Messages = must(run.NewInbox(row.message(effect, key)))
			transition, err := execution.Step(t.Context(), turn)
			if !errors.Is(err, row.failure) || transition.Valid() {
				t.Fatal("unrelated message advanced a tool obligation", transition, err)
			}
			if after := must(execution.Snapshot()); !before.Payload().Equal(after.Payload()) {
				t.Fatal("rejected input changed the owned continuation")
			}
		})
	}
	execution, effect := pendingToolExecution(t, definition)
	transition := advance(t, execution, 3, run.Completion{Effect: effect, Outcome: must(failedSettlement(errors.New("dispatcher refused")))})
	failure, found := transition.Failure()
	if !found || transition.Kind() != run.TransitionKindFail || transition.Consumed() != 1 || failure.Classification() != FailureDispatchRejected || failure.Message() != "dispatcher refused" {
		t.Fatal("definite dispatch failure lost its committed classification")
	}
}

func foreignExit() run.Exit {
	return run.Exit{Child: must(testTurn(1).Process.Child(must(run.ParseChildKey("foreign")))), Termination: must(must(run.ParsePayload([]byte(`{"output":null}`))).Decode[run.Termination]())}
}
