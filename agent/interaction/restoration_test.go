package interaction

import (
	"bytes"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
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

func TestCheckpointOwnsAwaitedModelAcrossSettlement(t *testing.T) {
	rt := conformancetest.Runtime(t, run.Config{CheckpointInterval: 1})
	program := compileTest(t, rt, Config{Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return finalResponse("done"), nil
	}))})
	handle := startInteraction(t, rt, program)
	awaitOutput(t, handle)
	history := mustValue(rt.History(t.Context(), handle.ID()))
	for _, entry := range history.Entries {
		checkpoint, ok := entry.Record.(run.Checkpoint)
		if !ok || len(checkpoint.Processes[0].Pending) != 1 {
			continue
		}
		log := run.Log{Root: history.Root, Entries: []run.Entry{entry}}
		var cut run.Log
		if err := jsonv2.Unmarshal(mustValue(jsonv2.Marshal(log)), &cut); err != nil {
			t.Fatal(err)
		}
		process := &cut.Entries[0].Record.(run.Checkpoint).Processes[0]
		if err := rt.Restorable(t.Context(), program, cut); err != nil {
			t.Fatal(err)
		}
		original := process.State
		raw := bytes.Replace(original.Payload().JSON(), []byte("{"), []byte(`{"pending_effect":"`+handle.ID().String()+`/99/0",`), 1)
		process.State = mustValue(run.NewExecutionState(original.Kind(), mustValue(run.ParsePayload(raw))))
		if err := rt.Restorable(t.Context(), program, cut); !errors.Is(err, ErrInvalidExecutionState) || !errors.Is(err, jsonv2.ErrUnknownName) {
			t.Fatalf("accepted a second effect owner: %v", err)
		}
		process.State = original
		id := process.Pending[0].Position.ID(handle.ID())
		process.Pending = nil
		process.Progress.CompletedEffects++
		process.Yielded = false
		if err := cut.Validate(); err != nil {
			t.Fatalf("invalid kernel fixture: %v", err)
		}
		if err := rt.Restorable(t.Context(), program, cut); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatalf("model restored with no pending operation or completion: %v", err)
		}
		process.Inbox = mustValue(run.NewInbox(run.Completion{Effect: id, Outcome: mustValue((resultEnvelope{ModelResult: finalResponse("done")}).settlement())}))
		if err := rt.Restorable(t.Context(), program, cut); err != nil {
			t.Fatalf("queued completion lost its binding: %v", err)
		}
		exec := mustValue(program.Definition().Restore(t.Context(), process.RestorePoint()))
		result := mustValue(exec.Step(t.Context(), run.Turn{Process: handle.ID(), Step: 2, Messages: process.Inbox}))
		if result.Kind() != run.TransitionKindComplete || result.Consumed() != 1 {
			t.Fatalf("queued model completion: %v", result)
		}
		return
	}
	t.Fatal("no in-flight model checkpoint")
}

func TestRestoreRequiresExplicitModelCallCount(t *testing.T) {
	definition := mustValue(newDefinition(Config{Name: "test.presence", Description: "Restore the model call count."}))
	initial := mustValue(definition.Start(mustValue(run.EncodePayload(testInput()))))
	checkpoint := mustValue(initial.Snapshot())
	if _, err := definition.Restore(t.Context(), run.RestorePoint{State: checkpoint}); err != nil {
		t.Fatalf("explicit zero model calls: %v", err)
	}
	for _, replacement := range []string{"", `"model_call_count":null,`} {
		raw := bytes.Replace(checkpoint.Payload().JSON(), []byte(`"model_call_count":0,`), []byte(replacement), 1)
		incomplete := mustValue(run.NewExecutionState(executionStateKind, mustValue(run.ParsePayload(raw))))
		if _, err := definition.Restore(t.Context(), run.RestorePoint{State: incomplete}); !errors.Is(err, ErrInvalidExecutionState) {
			t.Errorf("accepted incomplete checkpoint %s: %v", raw, err)
		}
	}
}

func TestRestorePreparationRequiresAnAvailableModelSequence(t *testing.T) {
	d := mustValue(newDefinition(Config{
		Name: "test.exhausted", Description: "Prepare the next model call.", ContextPreparer: unusedPreparer,
	}))
	state := executionState{
		Preparation:    &contextPreparation{},
		WorkingContext: workingContext{Input: testInput()}, ModelCallCount: math.MaxUint64,
	}
	if _, err := d.Restore(t.Context(), run.RestorePoint{State: mustValue(state.snapshot())}); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatalf("restored a preparation with no representable next sequence: %v", err)
	}
}

func interactionPoint(state executionState, effects ...run.EffectPosition) run.RestorePoint {
	snapshot := mustValue(state.snapshot())
	return runtest.RestorePoint(snapshot, testTurn(1).Process, effects...)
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
	steerID := mustValue(run.ParseSignalID("guidance"))
	validArtifact := artifactRecord{ModelCallSequence: 1, ToolCallID: "evidence", DelegateName: "worker", Output: mustValue(run.EncodePayload(delegateValue{Value: 1}))}
	state := func() executionState {
		return executionState{WorkingContext: workingContext{Input: testInput()}, ModelCallCount: 1}
	}
	withEvidence := func() executionState {
		value := state()
		value.ModelCallCount = 2
		value.ArtifactRecords = []artifactRecord{validArtifact}
		return value
	}
	evidence := mustValue(withEvidence().snapshot())
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(evidence, testTurn(1).Process, testTurn(4).EffectID(0).Position())); err != nil {
		t.Fatal("completed delegate evidence", err)
	}
	pending := withEvidence()
	pending.Preparation = &contextPreparation{}
	pending.ArtifactRecords[0].ModelCallSequence = pending.ModelCallCount
	cfg.ContextPreparer = unusedPreparer
	if _, err := mustValue(newDefinition(cfg)).Restore(t.Context(), runtest.RestorePoint(mustValue(pending.snapshot()), testTurn(1).Process, testTurn(4).EffectID(0).Position())); err != nil {
		t.Fatal("preparation discarded the preceding round", err)
	}
	cfg.CompletionValidator = nil
	if _, err := mustValue(newDefinition(cfg)).Restore(t.Context(), runtest.RestorePoint(evidence, testTurn(1).Process, testTurn(4).EffectID(0).Position())); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("accepted artifacts without a consumer", err)
	}
	valid := mustValue(state().snapshot())
	if bytes.Contains(valid.Payload().JSON(), []byte("pending_effect")) {
		t.Fatal("snapshot duplicated the Effect identity")
	}
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(valid, testTurn(1).Process, testTurn(1).EffectID(0).Position())); err != nil {
		t.Fatal("valid pending model failed to restore", err)
	}
	for _, effects := range [][]run.EffectPosition{nil, {testTurn(1).EffectID(1).Position()}, {reference.Position(), otherReference.Position()}} {
		if _, err := definition.Restore(t.Context(), runtest.RestorePoint(valid, testTurn(1).Process, effects...)); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatalf("restored single model with effects %v: %v", effects, err)
		}
	}
	round := func() executionState {
		return executionState{WorkingContext: workingContext{Input: testInput()}, ModelCallCount: 1, ToolRound: &toolCallRound{Response: callResponse(call), Batch: &callBatch{Invocations: []callInvocation{{reference: reference.Position()}}}}}
	}
	for _, row := range []struct {
		name   string
		base   func() executionState
		change func(*executionState)
	}{
		{"invalid working context", state, func(value *executionState) { value.WorkingContext = workingContext{} }},
		{"past model quota", state, func(value *executionState) { value.ModelCallCount = 5 }},
		{"unidentified steering", state, func(value *executionState) { value.PendingSteer = &steerBatch{Messages: testInput().Messages} }},
		{"repeated steering", state, func(value *executionState) {
			value.PendingSteer = &steerBatch{Messages: testInput().Messages, SignalIDs: []run.SignalID{steerID, steerID}}
		}},
		{"fresh state with unapplied steering", state, func(value *executionState) {
			value.ModelCallCount = 0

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
		{"running delegate for ordinary tool", round, func(value *executionState) {
			value.ToolRound.Batch.Invocations[0].progress = runningDelegate{}
		}},
		{"same-step continuation changes identity", round, func(value *executionState) {
			value.ToolRound.Batch.Invocations[0].progress = resumedCall{position: otherReference.Position()}
		}},
		{"duplicate logical reference", round, func(value *executionState) {
			value.ToolRound.Response = callResponse(call, second)
			value.ToolRound.Batch.Invocations = append(value.ToolRound.Batch.Invocations, callInvocation{reference: reference.Position()})
		}},
		{"too many concurrent obligations", round, func(value *executionState) {
			value.ToolRound.Response = callResponse(call, second)
			value.ToolRound.Batch.Invocations = append(value.ToolRound.Batch.Invocations, callInvocation{reference: otherReference.Position()})
		}},
		{"result without disposition", round, func(value *executionState) {
			value.ToolRound.Batch.Invocations[0] = callInvocation{reference: reference.Position(), progress: new(toolCallResult)}
		}},
		{"finished batch retained", round, func(value *executionState) {
			value.ToolRound.Batch.Invocations[0] = callInvocation{reference: reference.Position(), progress: &toolCallResult{Disposition: ResultSucceeded}}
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
			if _, err := definition.Restore(t.Context(), runtest.RestorePoint(encoded, testTurn(1).Process, reference.Position())); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("contradictory state was admitted or lost its classification: %v", err)
			}
		})
	}
}

func TestToolBatchBindsOnlyOutstandingKernelEffects(t *testing.T) {
	d := mustValue(newDefinition(Config{Name: "test.restore.pending", Description: "Bind calls to the kernel.", Tools: toolSetTest(t, scriptTool{name: "echo"})}))
	current, original := pendingToolExecution(t, d)
	state := mustValue(current.Snapshot())
	other := testTurn(4).EffectID(0)
	for _, effects := range [][]run.EffectPosition{nil, {other.Position()}, {original.Position(), other.Position()}} {
		if _, err := d.Restore(t.Context(), runtest.RestorePoint(state, testTurn(1).Process, effects...)); !errors.Is(err, ErrInvalidExecutionState) {
			t.Errorf("restored a call with mismatched kernel effects %v: %v", effects, err)
		}
	}
	current = mustValue(d.Restore(t.Context(), runtest.RestorePoint(state, testTurn(1).Process, original.Position())))
	question := mustValue(newInputRequest([]byte(`"Confirm?"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	advance(t, current, 4, run.Completion{Effect: original, Outcome: mustValue((toolDispatchResult{InputRequest: &question}).settlement())})
	state = mustValue(current.Snapshot())
	if _, err := d.Restore(t.Context(), runtest.RestorePoint(state, testTurn(1).Process, original.Position())); !errors.Is(err, ErrInvalidExecutionState) {
		t.Errorf("question still owned a settled effect: %v", err)
	}
	if _, err := d.Restore(t.Context(), run.RestorePoint{State: state}); err != nil {
		t.Fatal("a question needs no outstanding effect", err)
	}
}

func TestCallCheckpointHasOneProcessRelativeObligation(t *testing.T) {
	d := mustValue(newDefinition(Config{Name: "test.restore.obligation", Description: "Restore a single call.", Tools: toolSetTest(t, scriptTool{name: "echo"})}))
	current, effect := pendingToolExecution(t, d)
	state := mustValue(current.Snapshot())
	wire := state.Payload().JSON()
	issued := []byte(`"invocations":["3/0"]`)
	if !bytes.Contains(wire, issued) || bytes.Contains(wire, []byte(effect.Process.String())) {
		t.Fatalf("a declaration should retain only its position: %s", wire)
	}
	for name, shape := range map[string]string{
		"no progress":           `{"reference":"3/0"}`,
		"two obligations":       `{"reference":"3/0","continuation":"4/0","running":{}}`,
		"foreign position":      `{"reference":"3/0","continuation":"foreign/4/0"}`,
		"duplicate pending":     `{"reference":"3/0","pending":"3/0"}`,
		"child override":        `{"reference":"3/0","running":{"process":"interaction-test/unrelated"}}`,
		"input without request": `{"reference":"3/0","input":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			data := bytes.Replace(wire, issued, []byte(`"invocations":[`+shape+`]`), 1)
			broken := mustValue(run.NewExecutionState(state.Kind(), mustValue(run.ParsePayload(data))))
			if _, err := d.Restore(t.Context(), runtest.RestorePoint(broken, testTurn(1).Process, effect.Position())); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("accepted malformed obligation", err)
			}
		})
	}
}

func TestDelegateCannotAcknowledgeAnotherCallsChild(t *testing.T) {
	delegate := compiledDelegate(t, conformancetest.Compiler(t), "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	d := mustValue(newDefinition(Config{Name: "test.delegate.owners", Description: "Bind a start to its call.", Delegates: []Delegate{delegate}}))
	first := chat.ToolCall{ID: "first", Name: "worker", Arguments: `{"value":1}`}
	second := chat.ToolCall{ID: "second", Name: "worker", Arguments: `{"value":2}`}
	current := mustValue(d.Start(mustValue(run.EncodePayload(testInput()))))
	advance(t, current, 1)
	advance(t, current, 2, run.Completion{Effect: testTurn(1).EffectID(0), Outcome: mustValue((resultEnvelope{ModelResult: callResponse(first, second)}).settlement())})
	advance(t, current, 3)
	turn := testTurn(4)
	sibling := mustValue(turn.Process.Child(mustValue(DelegateChildKey(1, second))))
	turn.Messages = mustValue(run.NewInbox(run.Completion{Effect: testTurn(3).EffectID(0), Outcome: mustValue(run.NewSettlement(run.SettlementStatusSucceeded, mustValue(run.EncodePayload(sibling))))}))
	if _, err := current.Step(t.Context(), turn); !errors.Is(err, child.ErrInvalidMessage) {
		t.Fatal("another call's child answered the start", err)
	}
}

func TestRestoredDelegateBatchMustRetainItsDeclaredChildOwners(t *testing.T) {
	delegate := compiledDelegate(t, conformancetest.Compiler(t), "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	definition := mustValue(newDefinition(Config{Name: "test.restore.children", Description: "Bind restored obligations to their declared calls.", Delegates: []Delegate{delegate}}))
	firstCall := chat.ToolCall{ID: "first", Name: "worker", Arguments: `{"value":1}`}
	secondCall := chat.ToolCall{ID: "second", Name: "worker", Arguments: `{"value":2}`}
	firstRef, secondRef := testTurn(3).EffectID(0), testTurn(3).EffectID(1)
	base := func() executionState {
		return executionState{WorkingContext: workingContext{Input: testInput()}, ModelCallCount: 1, ToolRound: &toolCallRound{
			Response: callResponse(firstCall, secondCall), Batch: &callBatch{Invocations: []callInvocation{
				{reference: firstRef.Position()},
				{reference: secondRef.Position()},
			}},
		}}
	}
	if _, err := definition.Restore(t.Context(), interactionPoint(base(), firstRef.Position(), secondRef.Position())); err != nil {
		t.Fatal("valid pending delegation was rejected", err)
	}
	for _, row := range []struct {
		name   string
		change func(*executionState)
	}{
		{"missing sibling from the declared launch", func(state *executionState) {
			state.ToolRound.Batch.Invocations = state.ToolRound.Batch.Invocations[:1]
		}},
		{"tool continuation for delegate", func(state *executionState) {
			state.ToolRound.Batch.Invocations[0].progress = resumedCall{position: testTurn(4).EffectID(0).Position()}
		}},
		{"child start index differs from call slot", func(state *executionState) {
			changed := testTurn(3).EffectID(2)
			state.ToolRound.Batch.Invocations[0] = callInvocation{reference: changed.Position()}
		}},
		{"spawns claim separate steps", func(state *executionState) {
			changed := testTurn(4).EffectID(1)
			state.ToolRound.Batch.Invocations[1] = callInvocation{reference: changed.Position()}
		}},
		{"successful result violates child output", func(state *executionState) {
			state.ToolRound.Batch.Invocations[0] = callInvocation{reference: firstRef.Position(), progress: &toolCallResult{Disposition: ResultSucceeded, Output: tool.Output{Details: []byte(`"wrong child shape"`)}}}
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			state := base()
			row.change(&state)
			if _, err := definition.Restore(t.Context(), interactionPoint(state, firstRef.Position(), secondRef.Position())); !errors.Is(err, ErrInvalidExecutionState) {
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
				{reference: first.Position(), progress: resumedCall{position: continued.Position()}},
				{reference: second.Position(), progress: &toolCallResult{Disposition: ResultSucceeded}},
				{reference: third.Position(), progress: &toolCallResult{Disposition: ResultSucceeded}},
			}},
		}}
		invocation := &state.ToolRound.Batch.Invocations[0]
		pending := []run.EffectPosition{continued.Position()}
		if awaitingInput {
			invocation.progress = newInputWait(first.Position(), continued.Position(), question)
			pending = nil
		}
		if _, err := definition.Restore(t.Context(), interactionPoint(state, pending...)); err != nil {
			t.Fatal("valid partially completed batch was rejected", err)
		}
		if awaitingInput {
			invocation.progress = newInputWait(first.Position(), third.Position(), question)
		} else {
			invocation.progress = resumedCall{position: third.Position()}
			pending[0] = third.Position()
		}
		if _, err := definition.Restore(t.Context(), interactionPoint(state, pending...)); !errors.Is(err, ErrInvalidExecutionState) {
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
			pending := make([]run.EffectPosition, row.concurrency)
			for index := range pending {
				pending[index] = testTurn(3).EffectID(uint32(index)).Position()
			}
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
				state.ToolRound.Batch.Invocations[len(issued)-1] = callInvocation{reference: misplaced.Position()}
				if _, err := definition.Restore(t.Context(), interactionPoint(state, pending...)); !errors.Is(err, ErrInvalidExecutionState) {
					t.Errorf("restored a first batch split across slots or steps: %v, %v", misplaced, err)
				}
			}
			continued := testTurn(4).EffectID(0)
			shared := mustValue(snapshot.Payload().Decode[executionState]())
			resumed := append([]run.EffectPosition{continued.Position()}, pending[1:]...)
			shared.ToolRound.Batch.Invocations[0].progress = resumedCall{position: continued.Position()}
			shared.ToolRound.Batch.Invocations[1].progress = resumedCall{position: continued.Position()}
			if _, err := definition.Restore(t.Context(), interactionPoint(shared, resumed...)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("two continuations claimed one receipt", err)
			}
			resumed[1] = testTurn(4).EffectID(1).Position()
			shared.ToolRound.Batch.Invocations[1].progress = resumedCall{position: resumed[1]}
			if _, err := definition.Restore(t.Context(), interactionPoint(shared, resumed...)); err != nil {
				t.Fatal("distinct continuations failed to restore", err)
			}
			shared.ToolRound.Batch.Invocations[1].progress = resumedCall{position: testTurn(4).EffectID(uint32(row.concurrency)).Position()}
			if _, err := definition.Restore(t.Context(), interactionPoint(shared, resumed...)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("continuation occupied a slot beyond the concurrency limit", err)
			}
			first := mustValue(run.EncodePayload(issued[0]))
			gap := bytes.Replace(snapshot.Payload().JSON(), first.JSON(), []byte("null"), 1)
			broken := mustValue(run.NewExecutionState(executionStateKind, mustValue(run.ParsePayload(gap))))
			if _, err := definition.Restore(t.Context(), runtest.RestorePoint(broken, testTurn(1).Process, pending...)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("an issued prefix contained a missing invocation", err)
			}
			execution = mustValue(definition.Restore(t.Context(), runtest.RestorePoint(snapshot, testTurn(1).Process, pending...)))
			if row.concurrency == 2 {
				toolOutcome := mustValue((toolDispatchResult{Completion: &toolCallResult{Disposition: ResultSucceeded, Output: tool.NewTextOutput("first result")}}).settlement())
				advance(t, execution, 4, run.Completion{Effect: testTurn(3).EffectID(0), Outcome: toolOutcome})
				pending[0] = testTurn(4).EffectID(0).Position()
			}
			snapshot = mustValue(execution.Snapshot())
			if _, err := definition.Restore(t.Context(), runtest.RestorePoint(snapshot, testTurn(1).Process, pending...)); err != nil {
				t.Fatal("valid issued calls did not restore", err)
			}
			state := mustValue(snapshot.Payload().Decode[executionState]())
			calls := state.ToolRound.Batch.Invocations
			state.ToolRound.Batch.Invocations = calls[:2]
			if _, err := definition.Restore(t.Context(), interactionPoint(state, pending...)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("unstarted call left an available concurrency slot", err)
			}
			state.ToolRound.Batch.Invocations = calls
			calls[0].reference, calls[2].reference = calls[2].reference, calls[0].reference
			if _, err := definition.Restore(t.Context(), interactionPoint(state, pending...)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("provider calls claimed each other's committed effects", err)
			}
		})
	}
}
