package interaction

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestDelegateArtifactsRestoreWithTheOriginalCallOrder(t *testing.T) {
	delegate := compiledDelegate(t, conformancetest.Compiler(t), "worker", func(value delegateValue) (delegateValue, error) {
		return delegateValue{Value: value.Value * 2}, nil
	})
	definition := mustValue(newDefinition(Config{Name: "test.artifacts", Description: "Restore ordered typed evidence.", Delegates: []Delegate{delegate}, CompletionValidator: func(candidate CompletionCandidate) (CompletionDecision, error) {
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
	dispatcher := mustValue(newDispatcher(definition, Config{Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		models++
		if models == 1 {
			return callResponse(chat.ToolCall{ID: "first", Name: "worker", Arguments: `{"value":1}`}, chat.ToolCall{ID: "second", Name: "worker", Arguments: `{"value":2}`}), nil
		}
		return finalResponse("evidence complete"), nil
	}))}))
	result := conformancetest.Run(t, run.BindingConfig{Definition: definition, Children: []run.Program[run.Payload, run.Payload]{delegate.child.Program}, Dispatcher: dispatcher, Revision: "artifacts"}, run.Config{}, mustValue(run.EncodePayload(testInput())))
	output := mustValue(result.Output())
	value := mustValue(output.Decode[Output]())
	if value.ModelResponse.Text() != "evidence complete" || value.ModelCalls != 2 {
		t.Fatalf("output=%+v", value)
	}
}

func TestRestoreRequiresExplicitModelCallCount(t *testing.T) {
	definition := mustValue(newDefinition(Config{Name: "test.presence", Description: "Restore the model call count."}))
	initial := mustValue(definition.Start(mustValue(run.EncodePayload(testInput()))))
	checkpoint := mustValue(initial.Snapshot())
	if _, err := definition.Restore(t.Context(), checkpoint); err != nil {
		t.Fatalf("explicit zero model calls: %v", err)
	}
	for _, replacement := range []string{"", `"model_call_count":null,`} {
		raw := bytes.Replace(checkpoint.Payload().JSON(), []byte(`"model_call_count":0,`), []byte(replacement), 1)
		incomplete := mustValue(run.NewExecutionState(executionStateKind, mustValue(run.ParsePayload(raw))))
		if _, err := definition.Restore(t.Context(), incomplete); !errors.Is(err, ErrInvalidExecutionState) {
			t.Errorf("accepted incomplete checkpoint %s: %v", raw, err)
		}
	}
}

func TestRestorePreparationRequiresAnAvailableModelSequence(t *testing.T) {
	d := mustValue(newDefinition(Config{
		Name: "test.exhausted", Description: "Prepare the next model call.", ContextPreparer: unusedPreparer,
	}))
	state := executionState{
		PendingEffect: awaited.From(testTurn(1)), Preparation: &contextPreparation{},
		WorkingContext: workingContext{Input: testInput()}, ModelCallCount: math.MaxUint64,
	}
	if _, err := d.Restore(t.Context(), mustValue(state.snapshot())); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatalf("restored a preparation with no representable next sequence: %v", err)
	}
}

func TestRestoreRejectsContradictoryInteractionOwnership(t *testing.T) {
	delegate := compiledDelegate(t, conformancetest.Compiler(t), "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	tools := concurrentToolSetTest(t, 0, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }})
	cfg := Config{
		Name: "test.restore", Description: "Reject contradictory continuation facts.",
		Tools: tools, Delegates: []Delegate{delegate}, MaxModelCalls: run.NewQuota(4),
		CompletionValidator: func(CompletionCandidate) (CompletionDecision, error) { return AcceptCompletion(), nil },
	}
	definition := mustValue(newDefinition(cfg))
	call := requested("echo", "call")
	second := requested("echo", "second")
	reference := testTurn(3).EffectID(0)
	otherReference := testTurn(3).EffectID(1)
	foreign := run.EffectID{Process: mustValue(run.ParseProcessID("foreign")), Step: 3}
	request := mustValue(newInputRequest([]byte(`"approve"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	steerID := mustValue(run.ParseSignalID("guidance"))
	validArtifact := artifactRecord{ModelCallSequence: 1, ToolCallID: "evidence", DelegateName: "worker", Output: mustValue(run.EncodePayload(delegateValue{Value: 1}))}
	state := func() executionState {
		return executionState{WorkingContext: workingContext{Input: testInput()}, ModelCallCount: 1, PendingEffect: awaited.From(testTurn(1))}
	}
	withEvidence := func() executionState {
		value := state()
		value.ModelCallCount = 2
		value.ArtifactRecords = []artifactRecord{validArtifact}
		return value
	}
	evidence := mustValue(withEvidence().snapshot())
	if _, err := definition.Restore(t.Context(), evidence); err != nil {
		t.Fatal("completed delegate evidence", err)
	}
	pending := withEvidence()
	pending.Preparation = &contextPreparation{}
	pending.ArtifactRecords[0].ModelCallSequence = pending.ModelCallCount
	cfg.ContextPreparer = unusedPreparer
	if _, err := mustValue(newDefinition(cfg)).Restore(t.Context(), mustValue(pending.snapshot())); err != nil {
		t.Fatal("preparation discarded the preceding round", err)
	}
	cfg.CompletionValidator = nil
	if _, err := mustValue(newDefinition(cfg)).Restore(t.Context(), evidence); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("accepted artifacts without a consumer", err)
	}
	valid := mustValue(state().snapshot())
	if _, err := definition.Restore(t.Context(), valid); err != nil {
		t.Fatal("valid pending model failed to restore", err)
	}
	misplaced := bytes.Replace(valid.Payload().JSON(), []byte(`/0"`), []byte(`/1"`), 1)
	wrongSlot := mustValue(run.NewExecutionState(executionStateKind, mustValue(run.ParsePayload(misplaced))))
	if _, err := definition.Restore(t.Context(), wrongSlot); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("a lone model request occupied a second slot", err)
	}
	round := func() executionState {
		return executionState{WorkingContext: workingContext{Input: testInput()}, ModelCallCount: 1, ToolRound: &toolCallRound{Response: callResponse(call), Batch: &callBatch{Invocations: []callInvocation{{Reference: reference, Pending: &reference}}}}}
	}
	for _, row := range []struct {
		name   string
		base   func() executionState
		change func(*executionState)
	}{
		{"missing pending model", state, func(value *executionState) { value.PendingEffect = awaited.Single{} }},
		{"invalid working context", state, func(value *executionState) { value.WorkingContext = workingContext{} }},
		{"past model quota", state, func(value *executionState) { value.ModelCallCount = 5 }},
		{"unidentified steering", state, func(value *executionState) { value.PendingSteer = &steerBatch{Messages: testInput().Messages} }},
		{"repeated steering", state, func(value *executionState) {
			value.PendingSteer = &steerBatch{Messages: testInput().Messages, SignalIDs: []run.SignalID{steerID, steerID}}
		}},
		{"fresh state with unapplied steering", state, func(value *executionState) {
			value.ModelCallCount = 0
			value.PendingEffect = awaited.Single{}
			value.PendingSteer = &steerBatch{Messages: testInput().Messages, SignalIDs: []run.SignalID{steerID}}
		}},
		{"undeclared preparation", state, func(value *executionState) { value.Preparation = new(contextPreparation) }},
		{"pending model already has evidence", state, func(value *executionState) { value.ArtifactRecords = []artifactRecord{validArtifact} }},
		{"unknown artifact owner", withEvidence, func(value *executionState) {
			artifact := validArtifact
			artifact.DelegateName = "missing"
			value.ArtifactRecords = []artifactRecord{artifact}
		}},
		{"artifact beyond call count", state, func(value *executionState) {
			artifact := validArtifact
			artifact.ModelCallSequence = 2
			value.ArtifactRecords = []artifactRecord{artifact}
		}},
		{"artifact violates child schema", withEvidence, func(value *executionState) {
			artifact := validArtifact
			artifact.Output = mustValue(run.EncodePayload("wrong"))
			value.ArtifactRecords = []artifactRecord{artifact}
		}},
		{"repeated artifact", withEvidence, func(value *executionState) { value.ArtifactRecords = []artifactRecord{validArtifact, validArtifact} }},
		{"artifact order reversed", withEvidence, func(value *executionState) {
			value.ModelCallCount = 3
			later := validArtifact
			later.ModelCallSequence = 2
			value.ArtifactRecords = []artifactRecord{later, validArtifact}
		}},
		{"missing model proposal", round, func(value *executionState) { value.ToolRound.Response = nil }},
		{"unadmitted arguments in later proposal", round, func(value *executionState) {
			value.ToolRound.Batch = nil
			invalid := second
			invalid.Arguments = `{"undeclared":true}`
			value.ToolRound.Response = callResponse(call, invalid)
		}},
		{"unbound later proposal", round, func(value *executionState) {
			value.ToolRound.Batch = nil
			value.ToolRound.Response = callResponse(call, requested("missing", "unbound"))
		}},
		{"partially rejected truncated proposal", round, func(value *executionState) {
			value.ToolRound.Batch = nil
			value.ToolRound.Response = callResponse(call, second)
			value.ToolRound.Response.FinishReason = chat.FinishReasonLength
			value.ToolRound.Results = []toolCallResult{{Disposition: ResultRejected}}
		}},
		{"unrequested call", round, func(value *executionState) { value.ToolRound.Response = finalResponse("finished") }},
		{"unfinished call proposal", round, func(value *executionState) { value.ToolRound.Response.FinishReason = chat.FinishReasonStop }},
		{"truncated call dispatched", round, func(value *executionState) { value.ToolRound.Response.FinishReason = chat.FinishReasonLength }},
		{"call without model", round, func(value *executionState) { value.ModelCallCount = 0 }},
		{"missing invocation", round, func(value *executionState) { value.ToolRound.Batch.Invocations = nil }},
		{"empty invocation", round, func(value *executionState) {
			value.ToolRound.Batch.Invocations[0] = callInvocation{Reference: reference}
		}},
		{"delegate invocation for ordinary tool", round, func(value *executionState) {
			value.ToolRound.Batch.Invocations[0] = callInvocation{Reference: reference, Child: new(child.Pending(reference))}
		}},
		{"two owners of one obligation", round, func(value *executionState) {
			value.ToolRound.Batch.Invocations[0].Input = &inputWait{Effect: reference, Request: request}
		}},
		{"pending from foreign process", round, func(value *executionState) { value.ToolRound.Batch.Invocations[0].Pending = &foreign }},
		{"same-step continuation changes identity", round, func(value *executionState) { value.ToolRound.Batch.Invocations[0].Pending = &otherReference }},

		{"duplicate logical reference", round, func(value *executionState) {
			value.ToolRound.Response = callResponse(call, second)
			value.ToolRound.Batch.Invocations = append(value.ToolRound.Batch.Invocations, callInvocation{Reference: reference, Pending: &reference})
		}},
		{"too many concurrent obligations", round, func(value *executionState) {
			value.ToolRound.Response = callResponse(call, second)
			value.ToolRound.Batch.Invocations = append(value.ToolRound.Batch.Invocations, callInvocation{Reference: otherReference, Pending: &otherReference})
		}},
		{"result without disposition", round, func(value *executionState) {
			value.ToolRound.Batch.Invocations[0] = callInvocation{Reference: reference, Result: new(toolCallResult)}
		}},
		{"finished batch retained", round, func(value *executionState) {
			value.ToolRound.Batch.Invocations[0] = callInvocation{Reference: reference, Result: &toolCallResult{Disposition: ResultSucceeded}}
		}},
		{"tool result discloses unbound tool", round, func(value *executionState) {
			value.ToolRound.Batch = nil
			value.ToolRound.Results = []toolCallResult{{Disposition: ResultSucceeded, Discovery: &chat.ToolDiscoveryResult{Loaded: []string{"unknown"}}}}
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			value := row.base()
			row.change(&value)
			encoded, err := value.snapshot()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := definition.Restore(t.Context(), encoded); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("contradictory state was admitted or lost its classification: %v", err)
			}
		})
	}
}

func TestRestoredDelegateBatchMustRetainItsDeclaredChildOwners(t *testing.T) {
	delegate := compiledDelegate(t, conformancetest.Compiler(t), "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	definition := mustValue(newDefinition(Config{Name: "test.restore.children", Description: "Bind restored obligations to their declared calls.", Delegates: []Delegate{delegate}}))
	firstCall := chat.ToolCall{ID: "first", Name: "worker", Arguments: `{"value":1}`}
	secondCall := chat.ToolCall{ID: "second", Name: "worker", Arguments: `{"value":2}`}
	firstRef, secondRef := testTurn(3).EffectID(0), testTurn(3).EffectID(1)
	secondProcess := mustValue(secondRef.Process.Child(mustValue(DelegateChildKey(1, secondCall))))
	base := func() executionState {
		return executionState{WorkingContext: workingContext{Input: testInput()}, ModelCallCount: 1, ToolRound: &toolCallRound{
			Response: callResponse(firstCall, secondCall), Batch: &callBatch{Invocations: []callInvocation{
				{Reference: firstRef, Child: new(child.Pending(firstRef))},
				{Reference: secondRef, Child: new(child.Pending(secondRef))},
			}},
		}}
	}
	if _, err := definition.Restore(t.Context(), mustValue(base().snapshot())); err != nil {
		t.Fatal("valid pending delegation was rejected", err)
	}
	for _, row := range []struct {
		name   string
		change func(*executionState)
	}{
		{"missing sibling from the declared launch", func(state *executionState) {
			state.ToolRound.Batch.Invocations = state.ToolRound.Batch.Invocations[:1]
		}},
		{"undeclared child key", func(state *executionState) {
			process := mustValue(firstRef.Process.Child(mustValue(run.ParseChildKey("unrelated"))))
			state.ToolRound.Batch.Invocations[0].Child = new(child.Running(process))
		}},
		{"another call's child", func(state *executionState) {
			state.ToolRound.Batch.Invocations[0].Child = new(child.Running(secondProcess))
		}},
		{"child start index differs from call slot", func(state *executionState) {
			changed := testTurn(3).EffectID(2)
			state.ToolRound.Batch.Invocations[0] = callInvocation{Reference: changed, Child: new(child.Pending(changed))}
		}},
		{"spawns claim separate steps", func(state *executionState) {
			changed := testTurn(4).EffectID(1)
			state.ToolRound.Batch.Invocations[1] = callInvocation{Reference: changed, Child: new(child.Pending(changed))}
		}},
		{"successful result violates child output", func(state *executionState) {
			state.ToolRound.Batch.Invocations[0] = callInvocation{Reference: firstRef, Result: &toolCallResult{Disposition: ResultSucceeded, Output: tool.Output{Details: []byte(`"wrong child shape"`)}}}
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			state := base()
			row.change(&state)
			if _, err := definition.Restore(t.Context(), mustValue(state.snapshot())); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("restored delegation acquired another call's ownership", err)
			}
		})
	}
}

func TestRestoredContinuationCannotOwnAnotherCallsOriginalEffect(t *testing.T) {
	tools := concurrentToolSetTest(t, 2, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }})
	definition := mustValue(newDefinition(Config{Name: "test.restore.continuation", Description: "Keep logical and resumed calls disjoint.", Tools: tools}))
	first, second, third := testTurn(3).EffectID(0), testTurn(3).EffectID(1), testTurn(4).EffectID(0)
	continued := testTurn(6).EffectID(0)
	question := mustValue(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	for _, awaitingInput := range []bool{false, true} {
		state := executionState{WorkingContext: workingContext{Input: testInput()}, ModelCallCount: 1, ToolRound: &toolCallRound{
			Response: callResponse(requested("echo", "first"), requested("echo", "second"), requested("echo", "third")),
			Batch: &callBatch{Invocations: []callInvocation{
				{Reference: first, Pending: &continued},
				{Reference: second, Result: &toolCallResult{Disposition: ResultSucceeded}},
				{Reference: third, Result: &toolCallResult{Disposition: ResultSucceeded}},
			}},
		}}
		invocation := &state.ToolRound.Batch.Invocations[0]
		if awaitingInput {
			invocation.Pending = nil
			invocation.Input = &inputWait{Effect: continued, Request: question}
		}
		if _, err := definition.Restore(t.Context(), mustValue(state.snapshot())); err != nil {
			t.Fatal("valid partially completed batch was rejected", err)
		}
		if awaitingInput {
			invocation.Input.Effect = third
		} else {
			invocation.Pending = &third
		}
		if _, err := definition.Restore(t.Context(), mustValue(state.snapshot())); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatal("continuation claimed another call's original effect", err)
		}
	}
}

func TestRestorePreservesProviderOrderOfDirectToolEffects(t *testing.T) {
	for _, row := range []struct {
		name        string
		concurrency int
	}{
		{"concurrent calls", 3},
		{"limited concurrency", 2},
	} {
		t.Run(row.name, func(t *testing.T) {
			tools := concurrentToolSetTest(t, row.concurrency, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }})
			definition := mustValue(newDefinition(Config{Name: "test.restore.order", Description: "Bind results to the original provider order.", Tools: tools}))
			execution := mustValue(definition.Start(mustValue(run.EncodePayload(testInput()))))
			advance(t, execution, 1)
			modelOutcome := mustValue((resultEnvelope{ModelResult: callResponse(requested("echo", "first"), requested("echo", "second"), requested("echo", "third"))}).settlement())
			advance(t, execution, 2, run.Completion{Effect: testTurn(1).EffectID(0), Outcome: modelOutcome})
			advance(t, execution, 3)
			snapshot := mustValue(execution.Snapshot())
			issued := mustValue(snapshot.Payload().Decode[executionState]()).ToolRound.Batch.Invocations
			if len(issued) != row.concurrency {
				t.Fatalf("snapshot recorded %d invocations for %d issued Effects", len(issued), row.concurrency)
			}
			for _, misplaced := range []run.EffectID{
				testTurn(3).EffectID(uint32(row.concurrency)),
				testTurn(4).EffectID(0),
			} {
				state := mustValue(snapshot.Payload().Decode[executionState]())
				state.ToolRound.Batch.Invocations[len(issued)-1] = callInvocation{Reference: misplaced, Pending: &misplaced}
				if _, err := definition.Restore(t.Context(), mustValue(state.snapshot())); !errors.Is(err, ErrInvalidExecutionState) {
					t.Errorf("restored a first batch split across slots or steps: %v, %v", misplaced, err)
				}
			}
			continued := testTurn(4).EffectID(0)
			shared := mustValue(snapshot.Payload().Decode[executionState]())
			shared.ToolRound.Batch.Invocations[0].Pending = &continued
			shared.ToolRound.Batch.Invocations[1].Pending = &continued
			if _, err := definition.Restore(t.Context(), mustValue(shared.snapshot())); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("two continuations claimed one receipt", err)
			}
			shared.ToolRound.Batch.Invocations[1].Pending = new(testTurn(4).EffectID(1))
			if _, err := definition.Restore(t.Context(), mustValue(shared.snapshot())); err != nil {
				t.Fatal("distinct continuations failed to restore", err)
			}
			shared.ToolRound.Batch.Invocations[1].Pending = new(testTurn(4).EffectID(uint32(row.concurrency)))
			if _, err := definition.Restore(t.Context(), mustValue(shared.snapshot())); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("continuation occupied a slot beyond the concurrency limit", err)
			}
			first := mustValue(run.EncodePayload(issued[0]))
			gap := bytes.Replace(snapshot.Payload().JSON(), first.JSON(), []byte("null"), 1)
			broken := mustValue(run.NewExecutionState(executionStateKind, mustValue(run.ParsePayload(gap))))
			if _, err := definition.Restore(t.Context(), broken); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("an issued prefix contained a missing invocation", err)
			}
			execution = mustValue(definition.Restore(t.Context(), snapshot))
			if row.concurrency == 2 {
				toolOutcome := mustValue((toolDispatchResult{Completion: &toolCallResult{Disposition: ResultSucceeded, Output: tool.NewTextOutput("first result")}}).settlement())
				advance(t, execution, 4, run.Completion{Effect: testTurn(3).EffectID(0), Outcome: toolOutcome})
			}
			snapshot = mustValue(execution.Snapshot())
			if _, err := definition.Restore(t.Context(), snapshot); err != nil {
				t.Fatal("valid issued calls did not restore", err)
			}
			state := mustValue(snapshot.Payload().Decode[executionState]())
			calls := state.ToolRound.Batch.Invocations
			state.ToolRound.Batch.Invocations = calls[:2]
			if _, err := definition.Restore(t.Context(), mustValue(state.snapshot())); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("unstarted call left an available concurrency slot", err)
			}
			state.ToolRound.Batch.Invocations = calls
			calls[0].Reference, calls[2].Reference = calls[2].Reference, calls[0].Reference
			for i := range calls {
				call := &calls[i]
				if call.Pending != nil {
					call.Pending = new(call.Reference)
				}
			}
			if _, err := definition.Restore(t.Context(), mustValue(state.snapshot())); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("provider calls claimed each other's committed effects", err)
			}
		})
	}
}
