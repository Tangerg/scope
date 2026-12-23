package interaction

import (
	"bytes"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"slices"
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
	echo := scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }}
	config := Config{
		Name: "test.restore", Description: "Reject contradictory continuation facts.",
		Tools:               must(NewToolSet(ToolSetConfig{Revision: "test-tools", Entries: []ToolEntry{{Tool: echo}, {Delegate: delegate}}})),
		MaxModelCalls:       run.NewQuota(4),
		CompletionValidator: func(CompletionCandidate) (CompletionDecision, error) { return AcceptCompletion(), nil },
	}
	definition := must(newDefinition(config))
	call := requested("echo", "call")
	second := requested("echo", "second")
	reference := testTurn(3).EffectID(0)
	otherReference := testTurn(3).EffectID(1)
	question := must(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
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
		return recordedProgress(executionProgress{ModelCallCount: 1, ToolRound: &toolRound{Response: callResponse(call), Calls: []callState{{Reference: reference.Position()}}}})
	}
	followed := func(first toolCallResult) func(*executionRecord) {
		return func(record *executionRecord) {
			record.ToolRound = &toolRound{Response: callResponse(call, second), Calls: []callState{{Result: &first}, {Reference: reference.Position()}}}
		}
	}
	valid := round()
	followed(succeededCallResult(tool.NewTextOutput("done")))(&valid)
	if _, err := definition.Restore(t.Context(), recordPoint(valid, reference.Position())); err != nil {
		t.Fatal("valid partially completed round was rejected", err)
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
		{"finished round retained", round, func(record *executionRecord) {
			record.ToolRound.Calls = []callState{{Result: new(rejectedCallResult("refused"))}}
		}},
		{"unrequested call", round, func(record *executionRecord) { record.ToolRound.Response = finalResponse("finished") }},
		{"unfinished call proposal", round, func(record *executionRecord) { record.ToolRound.Response.FinishReason = chat.FinishReasonStop }},
		{"truncated call dispatched", round, func(record *executionRecord) { record.ToolRound.Response.FinishReason = chat.FinishReasonLength }},
		{"call without model", round, func(record *executionRecord) { record.ModelCallCount = 0 }},
		{"no call started", round, func(record *executionRecord) { record.ToolRound.Calls = nil }},
		{"tool call without its dispatch", round, func(record *executionRecord) { record.ToolRound.Calls[0] = callState{} }},
		{"call beyond the proposal", round, func(record *executionRecord) {
			record.ToolRound.Calls = []callState{{Result: new(rejectedCallResult("refused"))}, {Reference: reference.Position()}}
		}},
		{"continuation in the Step of its call", round, func(record *executionRecord) {
			record.ToolRound.Calls[0] = callState{Reference: otherReference.Position(), Continuation: reference.Position()}
		}},
		{"too many concurrent calls", round, func(record *executionRecord) {
			record.ToolRound.Response = callResponse(call, second)
			record.ToolRound.Calls = append(record.ToolRound.Calls, callState{Reference: otherReference.Position(), Input: &question})
		}},
		{"finished call keeps its dispatch", round, func(record *executionRecord) {
			followed(rejectedCallResult("refused"))(record)
			record.ToolRound.Calls[0].Reference = testTurn(2).EffectID(0).Position()
		}},
		{"result without disposition", round, followed(toolCallResult{})},
		{"tool result discloses unbound tool", round, followed(toolCallResult{Disposition: ResultSucceeded, Discovery: &chat.ToolDiscoveryResult{Loaded: []string{"unknown"}}})},
	} {
		t.Run(row.name, func(t *testing.T) {
			record := row.base()
			row.change(&record)
			for _, pending := range [][]run.EffectPosition{nil, {reference.Position()}} {
				if _, err := definition.Restore(t.Context(), recordPoint(record, pending...)); !errors.Is(err, ErrInvalidExecutionState) {
					t.Errorf("contradictory state awaiting %v was admitted or lost its classification: %v", pending, err)
				}
			}
		})
	}
}

func TestToolRoundBindsOnlyOutstandingKernelEffects(t *testing.T) {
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
	issued := []byte(`"calls":[{"reference":"2/0"}]`)
	if !bytes.Contains(wire, issued) || bytes.Contains(wire, []byte(effect.Process.String())) {
		t.Fatalf("a declaration should retain only its position: %s", wire)
	}
	for name, shape := range map[string]string{
		"bare position":         `"2/0"`,
		"result of a dispatch":  `{"reference":"2/0","result":{"disposition":"succeeded"}}`,
		"foreign position":      `{"reference":"2/0","continuation":"foreign/4/0"}`,
		"duplicate pending":     `{"reference":"2/0","pending":"2/0"}`,
		"child override":        `{"reference":"2/0","child":"interaction-test/unrelated"}`,
		"input without request": `{"reference":"2/0","input":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			data := bytes.Replace(wire, issued, []byte(`"calls":[`+shape+`]`), 1)
			broken := must(run.NewExecutionState(state.Kind(), must(run.ParsePayload(data))))
			if _, err := d.Restore(t.Context(), statePoint(broken, effect.Position())); !errors.Is(err, ErrInvalidExecutionState) {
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
		turn := testTurn(4)
		turn.Inbox = must(run.NewInbox(message))
		if _, err := current.Step(t.Context(), turn); !errors.Is(err, ErrInvalidProtocol) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRestoredDelegatesKeepOneSlotForEachStartedCall(t *testing.T) {
	delegate := compiledDelegate(t, conformancetest.Build, "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	definition := must(newDefinition(Config{Name: "test.restore.children", Description: "Bind restored children to their calls.", Tools: delegateSetTest(t, delegate)}))
	firstCall := chat.ToolCall{ID: "first", Name: "worker", Arguments: `{"value":1}`}
	secondCall := chat.ToolCall{ID: "second", Name: "worker", Arguments: `{"value":2}`}
	open, start := callState{}, testTurn(3).EffectID(0).Position()
	refused := callState{Result: new(rejectedCallResult("refused"))}
	misshapen := callState{Result: new(succeededCallResult(must(tool.NewJSONOutput([]byte(`"wrong child shape"`)))))}
	delegated := func(calls ...callState) executionRecord {
		return recordedProgress(executionProgress{ModelCallCount: 1, ToolRound: &toolRound{Response: callResponse(firstCall, secondCall), Calls: calls}})
	}
	for _, valid := range [][]callState{{open, open}, {refused, open}} {
		if _, err := definition.Restore(t.Context(), recordPoint(delegated(valid...))); err != nil {
			t.Fatal("valid open delegation was rejected", err)
		}
	}
	if _, err := definition.Restore(t.Context(), recordPoint(delegated(open, open), start)); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("a delegate call owned an outstanding Effect", err)
	}
	for name, calls := range map[string][]callState{
		"a sibling that never started":         {open},
		"a child no call declared":             {open, open, open},
		"every child answered":                 {refused, refused},
		"output violates the child contract":   {misshapen, open},
		"a delegate dispatched like a Tool":    {{Reference: start}, open},
		"a delegate asking for a Tool's input": {{Input: new(must(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`null`))))}, open},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := definition.Restore(t.Context(), recordPoint(delegated(calls...))); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("restored delegation acquired another call's ownership", err)
			}
		})
	}
}

func TestRestoredCallsCannotShareAnEffect(t *testing.T) {
	tools := concurrentToolSetTest(t, 2, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }})
	definition := must(newDefinition(Config{Name: "test.restore.continuation", Description: "Keep logical and resumed calls disjoint.", Tools: tools}))
	first, third := testTurn(3).EffectID(0).Position(), testTurn(4).EffectID(0).Position()
	continued := testTurn(6).EffectID(0).Position()
	question := must(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	for _, awaitingInput := range []bool{false, true} {
		resumed, pending := callState{Reference: first, Continuation: continued}, []run.EffectPosition{third, continued}
		if awaitingInput {
			resumed.Input, pending = &question, pending[:1]
		}
		state := recordedProgress(executionProgress{ModelCallCount: 1, ToolRound: &toolRound{
			Response: callResponse(requested("echo", "first"), requested("echo", "second"), requested("echo", "third")),
			Calls:    []callState{resumed, {Result: &toolCallResult{Disposition: ResultSucceeded}}, {Reference: third}},
		}})
		if _, err := definition.Restore(t.Context(), recordPoint(state, pending...)); err != nil {
			t.Fatal("valid partially completed round was rejected", err)
		}
		state.ToolRound.Calls[0].Continuation = third
		if _, err := definition.Restore(t.Context(), recordPoint(state, third)); !errors.Is(err, ErrInvalidExecutionState) {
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
			restore := func(effects []run.EffectPosition, change func([]callState) []callState) error {
				record := must(snapshot.Payload().Decode[executionRecord]())
				record.ToolRound.Calls = change(record.ToolRound.Calls)
				_, err := definition.Restore(t.Context(), recordPoint(record, effects...))
				return err
			}
			resume := func(positions ...run.EffectPosition) func([]callState) []callState {
				return func(calls []callState) []callState {
					for index, position := range positions {
						calls[index].Continuation = position
					}
					return calls
				}
			}
			next := testTurn(3)
			continued := []run.EffectPosition{next.EffectID(0).Position(), next.EffectID(1).Position()}
			resumed := append(slices.Clone(continued), pending[2:]...)
			if err := restore(resumed, resume(continued...)); err != nil {
				t.Fatal("distinct continuations failed to restore", err)
			}
			if err := restore(resumed, resume(continued[0], continued[0])); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("two continuations claimed one receipt", err)
			}
			if err := restore(pending, func(calls []callState) []callState { return append([]callState{{}}, calls[1:]...) }); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("an issued prefix contained a missing call", err)
			}
			execution = must(definition.Restore(t.Context(), statePoint(snapshot, pending...)))
			if row.concurrency == 2 {
				toolOutcome := must((toolDispatchResult{Completion: &toolCallResult{Disposition: ResultSucceeded, Output: tool.NewTextOutput("first result")}}).settlement())
				advance(t, execution, 3, run.Completion{Effect: testTurn(2).EffectID(0), Outcome: toolOutcome})
				pending = []run.EffectPosition{pending[1], testTurn(3).EffectID(0).Position()}
			}
			snapshot = must(execution.Snapshot())
			if err := restore(pending, func(calls []callState) []callState { return calls }); err != nil {
				t.Fatal("valid issued calls did not restore", err)
			}
			if err := restore(pending[:len(pending)-1], func(calls []callState) []callState { return calls[:2] }); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("unstarted call left an available concurrency slot", err)
			}
			if err := restore(pending, func(calls []callState) []callState {
				calls[1], calls[2] = calls[2], calls[1]
				return calls
			}); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("provider calls claimed each other's committed effects", err)
			}
		})
	}
}
