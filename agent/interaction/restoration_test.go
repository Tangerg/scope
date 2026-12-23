package interaction

import (
	"bytes"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"slices"
	"strconv"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestDelegateArtifactsRestoreWithTheOriginalCallOrder(t *testing.T) {
	delegate := compiledDelegate(t, conformancetest.Build, "worker", func(value delegateValue) (delegateValue, error) {
		return delegateValue{Value: value.Value * 2}, nil
	})
	definition := must(newDefinition(Config{Name: "test.artifacts", Description: "Restore ordered typed evidence.", Tools: delegateSetTest(t, delegate), CompletionValidator: func(candidate CompletionCandidate) (CompletionDecision, error) {
		artifacts := candidate.Artifacts()
		if len(artifacts) != 2 {
			return CompletionDecision{}, errors.New("missing delegated evidence")
		}
		for index, artifact := range artifacts {
			value, err := artifact.Output().Decode[delegateValue]()
			if err != nil || value.Value != (index+1)*2 || artifact.ModelCallSequence() != 1 || artifact.DelegateName() != "worker" || artifact.ToolCallID() != []string{"first", "second"}[index] {
				return CompletionDecision{}, errors.New("artifact order or identity changed")
			}
		}
		artifacts[0] = Artifact{}
		if candidate.Artifacts()[0].ToolCallID() != "first" {
			return CompletionDecision{}, errors.New("artifact projection aliases state")
		}
		return AcceptCompletion(), nil
	}}))
	models := 0
	dispatcher := must(newDispatcher(definition, Config{Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		models++
		if models == 1 {
			return callResponse(chat.ToolCall{ID: "first", Name: "worker", Arguments: `{"value":1}`}, chat.ToolCall{ID: "second", Name: "worker", Arguments: `{"value":2}`}), nil
		}
		return finalResponse("evidence complete"), nil
	}))}))
	result := conformancetest.Run(t, run.BindingConfig{Definition: definition, Children: []run.Program[run.Payload, run.Payload]{delegate.child.Program}, Dispatcher: dispatcher, Revision: "artifacts"}, run.Config{}, must(run.EncodePayload(testInput())))
	output := must(result.Output())
	value := must(output.Decode[Output]())
	if value.ModelResponse.Text() != "evidence complete" || value.ModelCalls != 2 {
		t.Fatalf("output=%+v", value)
	}
}

func TestCheckpointOwnsAwaitedModelAcrossSettlement(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{CheckpointInterval: 1})
	program := compileTest(t, runtime, Config{Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return finalResponse("done"), nil
	}))})
	handle := startInteraction(t, runtime, program)
	awaitOutput(t, handle)
	history := must(runtime.History(t.Context(), handle.ID()))
	for _, entry := range history.Entries {
		checkpoint, ok := entry.Record.(run.Checkpoint)
		if !ok || len(checkpoint.Processes[0].Pending) != 1 {
			continue
		}
		log := run.Log{Root: history.Root, Entries: []run.Entry{entry}}
		var cut run.Log
		if err := jsonv2.Unmarshal(must(jsonv2.Marshal(log)), &cut); err != nil {
			t.Fatal(err)
		}
		process := &cut.Entries[0].Record.(run.Checkpoint).Processes[0]
		if err := runtime.VerifyRecovery(t.Context(), program, cut); err != nil {
			t.Fatal(err)
		}
		original := process.State
		raw := bytes.Replace(original.Payload().JSON(), []byte("{"), []byte(`{"pending_effect":"`+handle.ID().String()+`/99/0",`), 1)
		process.State = must(run.NewExecutionState(original.Kind(), must(run.ParsePayload(raw))))
		if err := runtime.VerifyRecovery(t.Context(), program, cut); !errors.Is(err, run.ErrInvalidExecutionState) || !errors.Is(err, jsonv2.ErrUnknownName) {
			t.Fatalf("accepted a second effect owner: %v", err)
		}
		process.State = original
		id := process.Pending[0].Position.ID(handle.ID())
		process.Pending = nil
		process.Progress.CompletedEffects++
		process.Yielded = false
		process.Inbox = must(run.NewInbox(run.Completion{Effect: id, Outcome: must((resultEnvelope{ModelResult: finalResponse("done")}).settlement())}))
		if err := runtime.VerifyRecovery(t.Context(), program, cut); err != nil {
			t.Fatalf("queued completion lost its binding: %v", err)
		}
		execution := must(program.Definition().Restore(t.Context(), statePoint(process.State)))
		result := must(execution.Step(t.Context(), run.Turn{Process: handle.ID(), Step: 2, Inbox: process.Inbox}))
		if result.Kind() != run.TransitionKindComplete {
			t.Fatalf("queued model completion: %v", result)
		}
		return
	}
	t.Fatal("no in-flight model checkpoint")
}

func TestRestoreRequiresExplicitModelCallCount(t *testing.T) {
	definition := must(newDefinition(Config{Name: "test.presence", Description: "Restore the model call count."}))
	current := must(definition.Start(testPayload()))
	advance(t, current, 1)
	checkpoint := must(current.Snapshot())
	if _, err := definition.Restore(t.Context(), statePoint(checkpoint)); err != nil {
		t.Fatalf("explicit model call count: %v", err)
	}
	for _, replacement := range []string{"", `,"model_call_count":null`} {
		raw := bytes.Replace(checkpoint.Payload().JSON(), []byte(`,"model_call_count":1`), []byte(replacement), 1)
		incomplete := must(run.NewExecutionState(executionStateKind, must(run.ParsePayload(raw))))
		if _, err := definition.Restore(t.Context(), statePoint(incomplete)); !errors.Is(err, run.ErrInvalidExecutionState) {
			t.Errorf("accepted incomplete checkpoint %s: %v", raw, err)
		}
	}
}

func TestRestorePreparationRequiresAnAvailableModelSequence(t *testing.T) {
	d := must(newDefinition(Config{
		Name: "test.exhausted", Description: "Prepare the next model call.", ContextPreparer: unusedPreparer,
	}))
	record := recordedProgress(executionProgress{Preparation: &contextPreparation{}, ModelCallCount: math.MaxUint64})
	if _, err := d.Restore(t.Context(), recordPoint(record)); !errors.Is(err, run.ErrCounterExhausted) {
		t.Fatalf("restored a preparation with no representable next sequence: %v", err)
	}
}

func TestRestoreRefusesAStateItCannotContinue(t *testing.T) {
	d := must(newDefinition(Config{Name: "test.restore", Description: "Continue a recorded round.", Tools: toolSetTest(t, scriptTool{name: "echo"})}))
	first := callState{Reference: testTurn(2).EffectID(0).Position()}
	restore := func(conversation messageChange, later chat.ToolCall) error {
		_, err := d.Restore(t.Context(), recordPoint(executionRecord{Conversation: conversation, executionProgress: executionProgress{
			ModelCallCount: 1, ToolRound: &toolRound{Response: callResponse(requested("echo", "first"), later), Calls: []callState{first}},
		}}))
		return err
	}
	whole, second := messageChange{Keep: uint64(len(testInput().Messages))}, requested("echo", "second")
	if err := restore(whole, second); err != nil {
		t.Fatal(err)
	}
	undeclared := second
	undeclared.Arguments = `{"undeclared":true}`
	for name, err := range map[string]error{
		"no conversation":                    restore(messageChange{}, second),
		"more messages than the input holds": restore(messageChange{Keep: whole.Keep + 1}, second),
		"a later call with bad arguments":    restore(whole, undeclared),
		"a later call to an unbound tool":    restore(whole, requested("missing", "second")),
	} {
		if !errors.Is(err, ErrInvalidProtocol) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCallCheckpointHasOneProcessRelativeObligation(t *testing.T) {
	d := must(newDefinition(Config{Name: "test.restore.obligation", Description: "Restore a single call.", Tools: toolSetTest(t, scriptTool{name: "echo"})}))
	current, effect := pendingToolExecution(t, d)
	state := must(current.Snapshot())
	wire := state.Payload().JSON()
	issued := []byte(`"calls":[{"reference":"2/0"}]`)
	if !bytes.Contains(wire, issued) || bytes.Contains(wire, []byte(effect.Process.String())) {
		t.Fatalf("a declaration should retain only its position: %s", wire)
	}
	for name, shape := range map[string]string{
		"bare position":         `"2/0"`,
		"foreign position":      `{"reference":"2/0","continuation":"foreign/4/0"}`,
		"duplicate pending":     `{"reference":"2/0","pending":"2/0"}`,
		"child override":        `{"reference":"2/0","child":"interaction-test/unrelated"}`,
		"input without request": `{"reference":"2/0","input":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			data := bytes.Replace(wire, issued, []byte(`"calls":[`+shape+`]`), 1)
			broken := must(run.NewExecutionState(state.Kind(), must(run.ParsePayload(data))))
			if _, err := d.Restore(t.Context(), statePoint(broken)); !errors.Is(err, run.ErrInvalidExecutionState) {
				t.Fatal("accepted malformed obligation", err)
			}
		})
	}
}

func TestDelegateCallsAcceptOnlyTheirOwnOpenChildren(t *testing.T) {
	delegate := compiledDelegate(t, conformancetest.Build, "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	d := must(newDefinition(Config{Name: "test.delegate.owners", Description: "Bind a child to its call.", Tools: delegateSetTest(t, delegate)}))
	first := chat.ToolCall{ID: "first", Name: "worker", Arguments: `{"value":1}`}
	second := chat.ToolCall{ID: "second", Name: "worker", Arguments: `{"value":2}`}
	unasked := chat.ToolCall{ID: "unasked", Name: "worker", Arguments: `{"value":3}`}
	started := testTurn(2)
	named := func(parent run.ProcessID, call chat.ToolCall) run.ProcessID {
		return must(parent.Child(must(DelegateChildKey(1, call))))
	}
	rejection := func(id run.ProcessID) run.StartRejection {
		return run.StartRejection{Child: id, Failure: run.NewFailureClassification(run.FailureKindContract, "test.child.rejected").Failure("refused")}
	}
	answered := rejection(named(started.Process, first))
	for name, message := range map[string]run.Message{
		"a call answered twice":        answered,
		"a child no call started":      rejection(named(started.Process, unasked)),
		"another parent's child":       rejection(named(must(run.ParseProcessID("another")), second)),
		"a settlement of a call start": run.Completion{Effect: started.EffectID(1), Outcome: must(run.NewSettlement(run.SettlementStatusSucceeded, must(run.EncodePayload("started"))))},
	} {
		current := must(d.Start(must(run.EncodePayload(testInput()))))
		advance(t, current, 1)
		advance(t, current, 2, run.Completion{Effect: testTurn(1).EffectID(0), Outcome: must((resultEnvelope{ModelResult: callResponse(first, second)}).settlement())})
		if waiting := advance(t, current, 3, answered); waiting.EffectCount() != 0 {
			t.Fatal("one answered delegate ended the round")
		}
		current = must(d.Restore(t.Context(), statePoint(must(current.Snapshot()))))
		turn := testTurn(4)
		turn.Inbox = must(run.NewInbox(message))
		if _, err := current.Step(t.Context(), turn); !errors.Is(err, ErrInvalidProtocol) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRestoredRoundBindsEveryResultToItsCall(t *testing.T) {
	for _, limit := range []int{3, 2} {
		t.Run(strconv.Itoa(limit)+" at a time", func(t *testing.T) {
			tools := concurrentToolSetTest(t, limit, scriptTool{name: "echo", direct: true, classify: func(tool.Invocation) (string, bool) { return "", true }})
			d := must(newDefinition(Config{Name: "test.restore.order", Description: "Bind results to their calls.", Tools: tools}))
			current := must(d.Start(testPayload()))
			advance(t, current, 1)
			type runningCall struct {
				effect run.EffectID
				id     string
			}
			var running []runningCall
			var transition run.Transition
			step := func(step uint64, settled run.EffectID, outcome run.Settlement) {
				current = must(d.Restore(t.Context(), statePoint(must(current.Snapshot()))))
				transition = advance(t, current, step, run.Completion{Effect: settled, Outcome: outcome})
				for index, effect := range transition.Effects() {
					running = append(running, runningCall{testTurn(step).EffectID(uint32(index)), must(decodeEffect(effect.Payload())).ToolCall.Call.ID})
				}
			}
			order := []string{"first", "second", "third"}
			var calls []chat.ToolCall
			for _, id := range order {
				calls = append(calls, requested("echo", id))
			}
			step(2, testTurn(1).EffectID(0), must((resultEnvelope{ModelResult: callResponse(calls...)}).settlement()))
			for next := uint64(3); len(running) > 0; next++ {
				last := running[len(running)-1]
				running = running[:len(running)-1]
				step(next, last.effect, must(toolDispatchResult{Completion: new(succeededCallResult(tool.NewTextOutput(last.id)))}.settlement()))
			}
			output, completed := transition.Output()
			if !completed {
				t.Fatalf("the round ended with %v", transition.Kind())
			}
			var results []string
			for _, result := range must(output.Decode[Output]()).DirectToolResults {
				text, _ := result.Output.Text()
				if text != result.ID {
					t.Errorf("call %s received the result of %s", result.ID, text)
				}
				results = append(results, result.ID)
			}
			if !slices.Equal(results, order) {
				t.Fatalf("results in order %q, want %q", results, order)
			}
		})
	}
}
