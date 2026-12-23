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
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestDelegateArtifactsRestoreWithTheOriginalCallOrder(t *testing.T) {
	delegate := compiledDelegate(t, conformancetest.Build, "worker", func(value delegateValue) (delegateValue, error) {
		return delegateValue{Value: value.Value * 2}, nil
	})
	definition := must(newDefinition(Config{Name: "test.artifacts", Description: "Restore ordered typed evidence.", Delegates: []Delegate{delegate}, CompletionValidator: func(candidate CompletionCandidate) (CompletionDecision, error) {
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
		if err := runtime.VerifyRecovery(t.Context(), program, cut); !errors.Is(err, ErrInvalidExecutionState) || !errors.Is(err, jsonv2.ErrUnknownName) {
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
		if err := runtime.VerifyRecovery(t.Context(), program, cut); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatalf("model restored with no pending operation or completion: %v", err)
		}
		process.Inbox = must(run.NewInbox(run.Completion{Effect: id, Outcome: must((resultEnvelope{ModelResult: finalResponse("done")}).settlement())}))
		if err := runtime.VerifyRecovery(t.Context(), program, cut); err != nil {
			t.Fatalf("queued completion lost its binding: %v", err)
		}
		execution := must(program.Definition().Restore(t.Context(), process.RestorePoint()))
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
	checkpoint, pending := must(current.Snapshot()), testTurn(1).EffectID(0).Position()
	if _, err := definition.Restore(t.Context(), statePoint(checkpoint, pending)); err != nil {
		t.Fatalf("explicit model call count: %v", err)
	}
	for _, replacement := range []string{"", `,"model_call_count":null`} {
		raw := bytes.Replace(checkpoint.Payload().JSON(), []byte(`,"model_call_count":1`), []byte(replacement), 1)
		incomplete := must(run.NewExecutionState(executionStateKind, must(run.ParsePayload(raw))))
		if _, err := definition.Restore(t.Context(), statePoint(incomplete, pending)); !errors.Is(err, ErrInvalidExecutionState) {
			t.Errorf("accepted incomplete checkpoint %s: %v", raw, err)
		}
	}
}

func TestRestorePreparationIdentifiesItsSteers(t *testing.T) {
	d := must(newDefinition(Config{Name: "test.steered", Description: "Prepare a steered call.", ContextPreparer: unusedPreparer}))
	current := must(d.Start(testPayload()))
	advance(t, current, 1, steer(t, "guidance"))
	captured, pending := must(current.Snapshot()), testTurn(1).EffectID(0).Position()
	for _, test := range []struct {
		steers string
		want   error
	}{{`["guidance"]`, nil}, {`[null]`, ErrInvalidExecutionState}} {
		raw := bytes.Replace(captured.Payload().JSON(), []byte(`"steers":["guidance"]`), []byte(`"steers":`+test.steers), 1)
		state := must(run.NewExecutionState(executionStateKind, must(run.ParsePayload(raw))))
		if _, err := d.Restore(t.Context(), statePoint(state, pending)); !errors.Is(err, test.want) {
			t.Errorf("steers %s: %v", test.steers, err)
		}
	}
}

func TestRestorePreparationRequiresAnAvailableModelSequence(t *testing.T) {
	d := must(newDefinition(Config{
		Name: "test.exhausted", Description: "Prepare the next model call.", ContextPreparer: unusedPreparer,
	}))
	record := recordedProgress(executionProgress{Preparation: &contextPreparation{}, ModelCallCount: math.MaxUint64})
	if _, err := d.Restore(t.Context(), recordPoint(record, testTurn(1).EffectID(0).Position())); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatalf("restored a preparation with no representable next sequence: %v", err)
	}
}

func TestRestoreRejectsContradictoryInteractionOwnership(t *testing.T) {
	delegate := compiledDelegate(t, conformancetest.Build, "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	tools := concurrentToolSetTest(t, 0, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }})
	config := Config{
		Name: "test.restore", Description: "Reject contradictory continuation facts.",
		Tools: tools, Delegates: []Delegate{delegate}, MaxModelCalls: run.NewQuota(4),
		CompletionValidator: func(CompletionCandidate) (CompletionDecision, error) { return AcceptCompletion(), nil },
	}
	definition := must(newDefinition(config))
	call := requested("echo", "call")
	second := requested("echo", "second")
	reference := testTurn(3).EffectID(0)
	otherReference := testTurn(3).EffectID(1)
	validArtifact := artifactRecord{ModelCallSequence: 1, ToolCallID: "evidence", DelegateName: "worker", Output: must(run.EncodePayload(delegateValue{Value: 1}))}
	state := func() executionRecord {
		return recordedProgress(executionProgress{ModelCallCount: 1})
	}
	withEvidence := func() executionRecord {
		record := state()
		record.ModelCallCount = 2
		record.ArtifactRecords = []artifactRecord{validArtifact}
		return record
	}
	if _, err := definition.Restore(t.Context(), recordPoint(withEvidence(), testTurn(4).EffectID(0).Position())); err != nil {
		t.Fatal("completed delegate evidence", err)
	}
	pending := withEvidence()
	pending.Preparation = &contextPreparation{}
	pending.ArtifactRecords[0].ModelCallSequence = pending.ModelCallCount
	config.ContextPreparer = unusedPreparer
	if _, err := must(newDefinition(config)).Restore(t.Context(), recordPoint(pending, testTurn(4).EffectID(0).Position())); err != nil {
		t.Fatal("preparation discarded the preceding round", err)
	}
	config.CompletionValidator = nil
	if _, err := must(newDefinition(config)).Restore(t.Context(), recordPoint(withEvidence(), testTurn(4).EffectID(0).Position())); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("accepted artifacts without a consumer", err)
	}
	if _, err := definition.Restore(t.Context(), recordPoint(state(), testTurn(1).EffectID(0).Position())); err != nil {
		t.Fatal("valid pending model failed to restore", err)
	}
	for _, effects := range [][]run.EffectPosition{nil, {testTurn(1).EffectID(1).Position()}, {reference.Position(), otherReference.Position()}} {
		if _, err := definition.Restore(t.Context(), recordPoint(state(), effects...)); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatalf("restored single model with effects %v: %v", effects, err)
		}
	}
	round := func() executionRecord {
		return recordedProgress(executionProgress{ModelCallCount: 1, ToolRound: &toolCallRound{Response: callResponse(call), Batch: callBatch{Invocations: []callInvocation{{reference: reference.Position()}}}}})
	}
	for _, row := range []struct {
		name   string
		base   func() executionRecord
		change func(*executionRecord)
	}{
		{"missing conversation", state, func(record *executionRecord) { record.Conversation = messageChange{} }},
		{"conversation keeps more than the input declares", state, func(record *executionRecord) { record.Conversation.Keep++ }},
		{"nothing in flight", state, func(record *executionRecord) { record.ModelCallCount = 0 }},
		{"past model quota", state, func(record *executionRecord) { record.ModelCallCount = 5 }},
		{"undeclared preparation", state, func(record *executionRecord) { record.Preparation = new(contextPreparation) }},
		{"pending model already has evidence", state, func(record *executionRecord) { record.ArtifactRecords = []artifactRecord{validArtifact} }},
		{"unknown artifact owner", withEvidence, func(record *executionRecord) {
			artifact := validArtifact
			artifact.DelegateName = "missing"
			record.ArtifactRecords = []artifactRecord{artifact}
		}},
		{"artifact beyond call count", state, func(record *executionRecord) {
			artifact := validArtifact
			artifact.ModelCallSequence = 2
			record.ArtifactRecords = []artifactRecord{artifact}
		}},
		{"artifact violates child schema", withEvidence, func(record *executionRecord) {
			artifact := validArtifact
			artifact.Output = must(run.EncodePayload("wrong"))
			record.ArtifactRecords = []artifactRecord{artifact}
		}},
		{"repeated artifact", withEvidence, func(record *executionRecord) { record.ArtifactRecords = []artifactRecord{validArtifact, validArtifact} }},
		{"artifact order reversed", withEvidence, func(record *executionRecord) {
			record.ModelCallCount = 3
			later := validArtifact
			later.ModelCallSequence = 2
			record.ArtifactRecords = []artifactRecord{later, validArtifact}
		}},
		{"missing model proposal", round, func(record *executionRecord) { record.ToolRound.Response = nil }},
		{"unadmitted arguments in later proposal", round, func(record *executionRecord) {
			invalid := second
			invalid.Arguments = `{"undeclared":true}`
			record.ToolRound.Response = callResponse(call, invalid)
		}},
		{"unbound later proposal", round, func(record *executionRecord) {
			record.ToolRound.Response = callResponse(call, requested("missing", "unbound"))
		}},
		{"answered round retained", round, func(record *executionRecord) {
			record.ToolRound.Results = []toolCallResult{rejectedCallResult("refused")}
		}},
		{"unrequested call", round, func(record *executionRecord) { record.ToolRound.Response = finalResponse("finished") }},
		{"unfinished call proposal", round, func(record *executionRecord) { record.ToolRound.Response.FinishReason = chat.FinishReasonStop }},
		{"truncated call dispatched", round, func(record *executionRecord) { record.ToolRound.Response.FinishReason = chat.FinishReasonLength }},
		{"call without model", round, func(record *executionRecord) { record.ModelCallCount = 0 }},
		{"round between batches", round, func(record *executionRecord) { record.ToolRound.Batch = callBatch{} }},
		{"missing invocation", round, func(record *executionRecord) { record.ToolRound.Batch.Invocations = nil }},
		{"same-step continuation changes identity", round, func(record *executionRecord) {
			record.ToolRound.Batch.Invocations[0].progress = resumedCall{position: otherReference.Position()}
		}},
		{"duplicate logical reference", round, func(record *executionRecord) {
			record.ToolRound.Response = callResponse(call, second)
			record.ToolRound.Batch.Invocations = append(record.ToolRound.Batch.Invocations, callInvocation{reference: reference.Position()})
		}},
		{"too many concurrent obligations", round, func(record *executionRecord) {
			record.ToolRound.Response = callResponse(call, second)
			record.ToolRound.Batch.Invocations = append(record.ToolRound.Batch.Invocations, callInvocation{reference: otherReference.Position()})
		}},
		{"result without disposition", round, func(record *executionRecord) {
			record.ToolRound.Batch.Invocations[0] = callInvocation{reference: reference.Position(), progress: new(toolCallResult)}
		}},
		{"finished batch retained", round, func(record *executionRecord) {
			record.ToolRound.Batch.Invocations[0] = callInvocation{reference: reference.Position(), progress: &toolCallResult{Disposition: ResultSucceeded}}
		}},
		{"tool result discloses unbound tool", round, func(record *executionRecord) {
			record.ToolRound.Response = callResponse(call, second)
			record.ToolRound.Results = []toolCallResult{{Disposition: ResultSucceeded, Discovery: &chat.ToolDiscoveryResult{Loaded: []string{"unknown"}}}}
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			record := row.base()
			row.change(&record)
			if _, err := definition.Restore(t.Context(), recordPoint(record, reference.Position())); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("contradictory state was admitted or lost its classification: %v", err)
			}
		})
	}
}

func TestToolBatchBindsOnlyOutstandingKernelEffects(t *testing.T) {
	d := must(newDefinition(Config{Name: "test.restore.pending", Description: "Bind calls to the kernel.", Tools: toolSetTest(t, scriptTool{name: "echo"})}))
	current, original := pendingToolExecution(t, d)
	state := must(current.Snapshot())
	other := testTurn(4).EffectID(0)
	for _, effects := range [][]run.EffectPosition{nil, {other.Position()}, {original.Position(), other.Position()}} {
		if _, err := d.Restore(t.Context(), statePoint(state, effects...)); !errors.Is(err, ErrInvalidExecutionState) {
			t.Errorf("restored a call with mismatched kernel effects %v: %v", effects, err)
		}
	}
	current = must(d.Restore(t.Context(), statePoint(state, original.Position())))
	question := must(newInputRequest([]byte(`"Confirm?"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	advance(t, current, 4, run.Completion{Effect: original, Outcome: must((toolDispatchResult{InputRequest: &question}).settlement())})
	state = must(current.Snapshot())
	if _, err := d.Restore(t.Context(), statePoint(state, original.Position())); !errors.Is(err, ErrInvalidExecutionState) {
		t.Errorf("question still owned a settled effect: %v", err)
	}
	if _, err := d.Restore(t.Context(), statePoint(state)); err != nil {
		t.Fatal("a question needs no outstanding effect", err)
	}
}

func TestCallCheckpointHasOneProcessRelativeObligation(t *testing.T) {
	d := must(newDefinition(Config{Name: "test.restore.obligation", Description: "Restore a single call.", Tools: toolSetTest(t, scriptTool{name: "echo"})}))
	current, effect := pendingToolExecution(t, d)
	state := must(current.Snapshot())
	wire := state.Payload().JSON()
	issued := []byte(`"invocations":["2/0"]`)
	if !bytes.Contains(wire, issued) || bytes.Contains(wire, []byte(effect.Process.String())) {
		t.Fatalf("a declaration should retain only its position: %s", wire)
	}
	for name, shape := range map[string]string{
		"no progress":           `{"reference":"2/0"}`,
		"two obligations":       `{"reference":"2/0","continuation":"4/0","result":{"disposition":"succeeded"}}`,
		"foreign position":      `{"reference":"2/0","continuation":"foreign/4/0"}`,
		"duplicate pending":     `{"reference":"2/0","pending":"2/0"}`,
		"child override":        `{"reference":"2/0","child":"interaction-test/unrelated"}`,
		"input without request": `{"reference":"2/0","input":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			data := bytes.Replace(wire, issued, []byte(`"invocations":[`+shape+`]`), 1)
			broken := must(run.NewExecutionState(state.Kind(), must(run.ParsePayload(data))))
			if _, err := d.Restore(t.Context(), statePoint(broken, effect.Position())); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("accepted malformed obligation", err)
			}
		})
	}
}

func TestDelegateCallsAcceptOnlyTheirOwnOpenChildren(t *testing.T) {
	delegate := compiledDelegate(t, conformancetest.Build, "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	d := must(newDefinition(Config{Name: "test.delegate.owners", Description: "Bind a child to its call.", Delegates: []Delegate{delegate}}))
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
			t.Fatal("one answered delegate ended the batch")
		}
		turn := testTurn(4)
		turn.Inbox = must(run.NewInbox(message))
		if _, err := current.Step(t.Context(), turn); !errors.Is(err, ErrInvalidProtocol) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRestoredDelegateBatchMustRetainItsDeclaredChildOwners(t *testing.T) {
	delegate := compiledDelegate(t, conformancetest.Build, "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	definition := must(newDefinition(Config{Name: "test.restore.children", Description: "Bind restored obligations to their declared calls.", Delegates: []Delegate{delegate}}))
	firstCall := chat.ToolCall{ID: "first", Name: "worker", Arguments: `{"value":1}`}
	secondCall := chat.ToolCall{ID: "second", Name: "worker", Arguments: `{"value":2}`}
	open := child.Unbound()
	base := func() executionRecord {
		return recordedProgress(executionProgress{ModelCallCount: 1, ToolRound: &toolCallRound{
			Response: callResponse(firstCall, secondCall), Delegates: child.NewGroup(open, open),
		}})
	}
	if _, err := definition.Restore(t.Context(), recordPoint(base())); err != nil {
		t.Fatal("valid open delegation was rejected", err)
	}
	start := testTurn(3).EffectID(0).Position()
	if _, err := definition.Restore(t.Context(), recordPoint(base(), start)); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("a delegate call owned an outstanding Effect", err)
	}
	var wrongShape run.Termination
	if err := jsonv2.Unmarshal([]byte(`{"output":"wrong child shape"}`), &wrongShape); err != nil {
		t.Fatal(err)
	}
	refused := child.Rejected(run.NewFailureClassification(run.FailureKindContract, "test.child.rejected").Failure("refused"))
	for _, row := range []struct {
		name   string
		change func(*toolCallRound)
	}{
		{"missing sibling from the declared launch", func(round *toolCallRound) { round.Delegates = child.NewGroup(open) }},
		{"a child no call declared", func(round *toolCallRound) { round.Delegates = child.NewGroup(open, open, open) }},
		{"every child answered", func(round *toolCallRound) { round.Delegates = child.NewGroup(refused, refused) }},
		{"output violates the child contract", func(round *toolCallRound) { round.Delegates = child.NewGroup(child.Exited(wrongShape), open) }},
		{"a Tool dispatch beside the children", func(round *toolCallRound) {
			round.Batch = callBatch{Invocations: []callInvocation{{reference: start}}}
		}},
		{"a Tool dispatch instead of the children", func(round *toolCallRound) {
			round.Batch, round.Delegates = callBatch{Invocations: []callInvocation{{reference: start}}}, child.Group{}
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			state := base()
			row.change(state.ToolRound)
			if _, err := definition.Restore(t.Context(), recordPoint(state)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("restored delegation acquired another call's ownership", err)
			}
		})
	}
}

func TestRestoredContinuationCannotOwnAnotherCallsOriginalEffect(t *testing.T) {
	tools := concurrentToolSetTest(t, 2, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }})
	definition := must(newDefinition(Config{Name: "test.restore.continuation", Description: "Keep logical and resumed calls disjoint.", Tools: tools}))
	first, second, third := testTurn(3).EffectID(0), testTurn(3).EffectID(1), testTurn(4).EffectID(0)
	continued := testTurn(6).EffectID(0)
	question := must(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	for _, awaitingInput := range []bool{false, true} {
		state := recordedProgress(executionProgress{ModelCallCount: 1, ToolRound: &toolCallRound{
			Response: callResponse(requested("echo", "first"), requested("echo", "second"), requested("echo", "third")),
			Batch: callBatch{Invocations: []callInvocation{
				{reference: first.Position(), progress: resumedCall{position: continued.Position()}},
				{reference: second.Position(), progress: &toolCallResult{Disposition: ResultSucceeded}},
				{reference: third.Position(), progress: &toolCallResult{Disposition: ResultSucceeded}},
			}},
		}})
		invocation := &state.ToolRound.Batch.Invocations[0]
		pending := []run.EffectPosition{continued.Position()}
		if awaitingInput {
			invocation.progress = newInputWait(first.Position(), continued.Position(), question)
			pending = nil
		}
		if _, err := definition.Restore(t.Context(), recordPoint(state, pending...)); err != nil {
			t.Fatal("valid partially completed batch was rejected", err)
		}
		if awaitingInput {
			invocation.progress = newInputWait(first.Position(), third.Position(), question)
		} else {
			invocation.progress = resumedCall{position: third.Position()}
			pending[0] = third.Position()
		}
		if _, err := definition.Restore(t.Context(), recordPoint(state, pending...)); !errors.Is(err, ErrInvalidExecutionState) {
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
			definition := must(newDefinition(Config{Name: "test.restore.order", Description: "Bind results to the original provider order.", Tools: tools}))
			execution := must(definition.Start(must(run.EncodePayload(testInput()))))
			advance(t, execution, 1)
			modelOutcome := must((resultEnvelope{ModelResult: callResponse(requested("echo", "first"), requested("echo", "second"), requested("echo", "third"))}).settlement())
			advance(t, execution, 2, run.Completion{Effect: testTurn(1).EffectID(0), Outcome: modelOutcome})
			pending := make([]run.EffectPosition, row.concurrency)
			for index := range pending {
				pending[index] = testTurn(2).EffectID(uint32(index)).Position()
			}
			snapshot := must(execution.Snapshot())
			issued := must(snapshot.Payload().Decode[executionRecord]()).ToolRound.Batch.Invocations
			if len(issued) != row.concurrency {
				t.Fatalf("snapshot recorded %d invocations for %d issued Effects", len(issued), row.concurrency)
			}
			for _, misplaced := range []run.EffectID{
				testTurn(2).EffectID(uint32(row.concurrency)),
				testTurn(3).EffectID(0),
			} {
				state := must(snapshot.Payload().Decode[executionRecord]())
				state.ToolRound.Batch.Invocations[len(issued)-1] = callInvocation{reference: misplaced.Position()}
				if _, err := definition.Restore(t.Context(), recordPoint(state, pending...)); !errors.Is(err, ErrInvalidExecutionState) {
					t.Errorf("restored a first batch split across slots or steps: %v, %v", misplaced, err)
				}
			}
			continued := testTurn(3).EffectID(0)
			shared := must(snapshot.Payload().Decode[executionRecord]())
			resumed := append([]run.EffectPosition{continued.Position()}, pending[1:]...)
			shared.ToolRound.Batch.Invocations[0].progress = resumedCall{position: continued.Position()}
			shared.ToolRound.Batch.Invocations[1].progress = resumedCall{position: continued.Position()}
			if _, err := definition.Restore(t.Context(), recordPoint(shared, resumed...)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("two continuations claimed one receipt", err)
			}
			resumed[1] = testTurn(3).EffectID(1).Position()
			shared.ToolRound.Batch.Invocations[1].progress = resumedCall{position: resumed[1]}
			if _, err := definition.Restore(t.Context(), recordPoint(shared, resumed...)); err != nil {
				t.Fatal("distinct continuations failed to restore", err)
			}
			shared.ToolRound.Batch.Invocations[1].progress = resumedCall{position: testTurn(3).EffectID(uint32(row.concurrency)).Position()}
			if _, err := definition.Restore(t.Context(), recordPoint(shared, resumed...)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("continuation occupied a slot beyond the concurrency limit", err)
			}
			first := must(run.EncodePayload(issued[0]))
			gap := bytes.Replace(snapshot.Payload().JSON(), first.JSON(), []byte("null"), 1)
			broken := must(run.NewExecutionState(executionStateKind, must(run.ParsePayload(gap))))
			if _, err := definition.Restore(t.Context(), statePoint(broken, pending...)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("an issued prefix contained a missing invocation", err)
			}
			execution = must(definition.Restore(t.Context(), statePoint(snapshot, pending...)))
			if row.concurrency == 2 {
				toolOutcome := must((toolDispatchResult{Completion: &toolCallResult{Disposition: ResultSucceeded, Output: tool.NewTextOutput("first result")}}).settlement())
				advance(t, execution, 3, run.Completion{Effect: testTurn(2).EffectID(0), Outcome: toolOutcome})
				pending[0] = testTurn(3).EffectID(0).Position()
			}
			snapshot = must(execution.Snapshot())
			if _, err := definition.Restore(t.Context(), statePoint(snapshot, pending...)); err != nil {
				t.Fatal("valid issued calls did not restore", err)
			}
			state := must(snapshot.Payload().Decode[executionRecord]())
			calls := state.ToolRound.Batch.Invocations
			state.ToolRound.Batch.Invocations = calls[:2]
			if _, err := definition.Restore(t.Context(), recordPoint(state, pending...)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("unstarted call left an available concurrency slot", err)
			}
			state.ToolRound.Batch.Invocations = calls
			calls[0].reference, calls[2].reference = calls[2].reference, calls[0].reference
			if _, err := definition.Restore(t.Context(), recordPoint(state, pending...)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("provider calls claimed each other's committed effects", err)
			}
		})
	}
}
