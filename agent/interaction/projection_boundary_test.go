package interaction

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/workflow"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

func TestPublicIntentDecodersPreserveVariantAndDetachedRequest(t *testing.T) {
	input := testInput()
	sent := input.view()
	sent.Tools = []tool.Definition{scriptTool{name: "echo"}.Definition()}
	model := effectEnvelope{ModelCall: &ModelCallIntent{Sequence: 41, Request: sent}}
	modelEffect := mustValue(model.effect(unrepeatable))
	declared, err := DecodeDispatchIntent(modelEffect)
	request, recognized := declared.(ModelCallIntent)
	if err != nil || !recognized || request.Sequence != 41 || len(request.Request.Tools) != 1 || request.Request.Tools[0].Name != "echo" {
		t.Fatalf("model intent=%+v recognized=%t error=%v", request, recognized, err)
	}
	request.Request.Messages[0].Parts[0].Text = "mutated"
	decoded, decodeErr := DecodeDispatchIntent(modelEffect)
	retained, ok := decoded.(ModelCallIntent)
	if decodeErr != nil || !ok || retained.Request.Messages[0].Parts[0].Text != "work" {
		t.Fatal("model projection changed the persisted request", decodeErr)
	}
	if !retained.Request.Tools[0].InputSchema.Equal(scriptTool{name: "echo"}.Definition().InputSchema) {
		t.Fatal("model projection changed the persisted tool contract")
	}
	call := requested("echo", "one")
	question := mustValue(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`{"private":true}`)))
	reference := testTurn(1).EffectID(1)
	for _, resume := range []*toolResume{nil, {InputRequest: question, Reference: reference, InputResponse: []byte(`true`)}} {
		effect := mustValue(toolDispatchRequest{Call: call, Resume: resume}.effect(toolManifest{}))
		value, decodeErr := DecodeDispatchIntent(effect)
		observed, present := value.(ToolCallIntent)
		origin := observed.ContinuationOf
		if decodeErr != nil || !present || observed.Call != call || (resume != nil) != origin.Valid() || resume != nil && origin != reference {
			t.Fatal("tool intent lost its exact call or continuation", observed, decodeErr)
		}
	}
	child := mustValue(testTurn(1).Process.Child(mustValue(run.ParseChildKey("child"))))
	preparation := mustValue(run.NewDispatcherEffect(mustValue(run.EncodePayload(effectEnvelope{Preparation: &modelRequest{ModelCallSequence: 41, Request: workingContext{Input: input}}})), unrepeatable))
	if preparationIntent, ok := mustValue(DecodeDispatchIntent(preparation)).(PreparationIntent); !ok || preparationIntent.Sequence != 41 {
		t.Fatal("preparation lost its model sequence")
	}
	for _, effect := range []run.Effect{{}, mustValue(run.NewChildCancelEffect(child, "finished"))} {
		if intent, err := DecodeDispatchIntent(effect); err != nil || intent != nil {
			t.Fatal("kernel effect acquired interaction semantics", err)
		}
	}
	for _, raw := range []string{`null`, `{}`, `{"model_call":{}}`, `{"tool_call":{}}`, `{"model_call":{},"tool_call":{}}`} {
		effect := mustValue(run.NewDispatcherEffect(mustValue(run.ParsePayload([]byte(raw))), unrepeatable))
		if intent, err := DecodeDispatchIntent(effect); err == nil || intent != nil {
			t.Fatal("malformed dispatcher operation admitted", raw)
		}
	}
}

func TestModelResultCarriesOneCompleteGeneration(t *testing.T) {
	terminal := &chat.Response{FinishReason: chat.FinishReasonStop}
	settlement := mustValue((resultEnvelope{ModelResult: terminal}).settlement())
	expected := mustValue(run.ParsePayload([]byte(`{"model_result":{"finish_reason":"stop"}}`)))
	if !settlement.Payload().Equal(expected) {
		t.Fatalf("terminal result = %s", settlement.Payload().JSON())
	}
	projected := mustValue(DecodeModelSettlement(settlement))
	if projected.Outcome != ModelOutcomeSucceeded || projected.Response == nil || projected.Response.Message != nil || projected.Response.FinishReason != chat.FinishReasonStop {
		t.Fatalf("terminal projection = %+v", projected)
	}
	for _, raw := range []string{
		`{"model_result":null}`,
		`{"model_result":{}}`,
		`{"model_result":{"response":{"finish_reason":"stop"}}}`,
		`{"model_result":{"response":{"output":{"finish_reason":"stop"}}}}`,
		`{"model_result":{"finish_reason":"stop","message":{"role":"user","parts":[{"kind":"text","text":"x"}]}}}`,
	} {
		outcome := mustValue(run.NewSettlement(run.SettlementStatusSucceeded, mustValue(run.ParsePayload([]byte(raw)))))
		if _, err := DecodeModelSettlement(outcome); !errors.Is(err, ErrInvalidProtocol) {
			t.Errorf("invalid generation %s = %v", raw, err)
		}
	}
}

func TestSettlementRejectsInvalidObservedWorkBeforePublication(t *testing.T) {
	invalid := &chat.Response{FinishReason: "future"}
	_, success := (resultEnvelope{ModelResult: invalid}).settlement()
	_, failure := (failureEvidence{Response: invalid}).settlement(FailureModelFailed, "rejected")
	_, unknown := (dispatchUncertainty{Model: &modelUncertainty{Diagnostic: "lost", Response: invalid}}).settlement()
	for _, err := range []error{success, failure, unknown} {
		if !errors.Is(err, chat.ErrInvalidResponse) {
			t.Errorf("invalid generation = %v", err)
		}
	}
}

func TestPublicSettlementDecodersRequireTheMatchingEvidenceVariant(t *testing.T) {
	call := requested("echo", "one")
	model := mustValue((resultEnvelope{ModelResult: finalResponse("done")}).settlement())
	toolResult := mustValue((toolDispatchResult{Completion: &toolCallResult{Disposition: ResultSucceeded, Output: tool.NewTextOutput("echo")}}).settlement())
	failure := mustValue(run.NewFailure(FailureModelFailed.Kind(), FailureModelFailed.Code(), "rejected"))
	nullDetails := mustValue(run.NewFailedSettlement(failure, mustValue(run.ParsePayload([]byte(`null`)))))
	for _, outcome := range []run.Settlement{{}, toolResult, mustValue(run.NewSettlement(run.SettlementStatusSucceeded, mustValue(run.ParsePayload([]byte(`{}`))))), nullDetails} {
		if _, err := DecodeModelSettlement(outcome); err == nil {
			t.Fatal("model decoder admitted another or missing outcome")
		}
	}
	for _, outcome := range []run.Settlement{{}, model, mustValue(run.NewSettlement(run.SettlementStatusSucceeded, mustValue(run.ParsePayload([]byte(`{}`))))), nullDetails} {
		if _, err := DecodeToolSettlement(call, outcome); err == nil {
			t.Fatal("tool decoder admitted another or missing outcome")
		}
	}
	if _, err := DecodeToolSettlement(chat.ToolCall{}, toolResult); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatal("tool result fabricated call identity", err)
	}
	for _, sample := range []struct {
		status run.SettlementStatus
		wire   string
	}{
		{run.SettlementStatusFailed, `{"diagnostic":" rejected "}`},
		{run.SettlementStatusFailed, `{"model":{"diagnostic":"rejected","not_executed":true,"response":{"finish_reason":"stop"}}}`},
		{run.SettlementStatusUnknown, `{"model":{"diagnostic":"lost","response":{}}}`},
		{run.SettlementStatusUnknown, `{"model":{"diagnostic":"lost"},"tool":{"diagnostic":"lost"}}`},
		{run.SettlementStatusUnknown, `{"model":{"diagnostic":"lost"},"preparation":"lost"}`},
		{run.SettlementStatusUnknown, `{"tool":{"diagnostic":" "}}`},
		{run.SettlementStatusUnknown, `{"tool":{"diagnostic":"lost","evidence":{"content":[{"kind":"unknown"}]}}}`},
	} {
		var outcome run.Settlement
		if sample.status == run.SettlementStatusFailed {
			outcome = mustValue(run.NewFailedSettlement(failure, mustValue(run.ParsePayload([]byte(sample.wire)))))
		} else {
			outcome = mustValue(run.NewSettlement(sample.status, mustValue(run.ParsePayload([]byte(sample.wire)))))
		}
		if _, err := DecodeModelSettlement(outcome); err == nil {
			t.Fatal("invalid failure became model evidence", sample.wire)
		}
		if _, err := DecodeToolSettlement(call, outcome); err == nil {
			t.Fatal("invalid failure became tool evidence", sample.wire)
		}
	}
	failed := mustValue(failedSettlement(errors.New("local admission rejected")))
	observedFailure := mustValue(DecodeToolSettlement(call, failed))
	if observedFailure.Outcome != ToolOutcomeDispatchFailed || observedFailure.Failure != "local admission rejected" || observedFailure.Result != nil || observedFailure.Evidence != nil {
		t.Fatal("definite local rejection acquired external evidence")
	}
	uncertain := mustValue((dispatchUncertainty{Tool: &toolUncertainty{Diagnostic: "acknowledgment lost", Evidence: new(tool.NewTextOutput("unconfirmed output"))}}).settlement())
	evidence := mustValue(DecodeToolSettlement(call, uncertain))
	evidence.Evidence.Content[0].Text = "changed"
	retained := mustValue(DecodeToolSettlement(call, uncertain))
	if retained.Evidence.Content[0].Text != "unconfirmed output" || retained.Result != nil || retained.Outcome != ToolOutcomeUnknown {
		t.Fatal("unknown evidence became final or was mutated")
	}
	emptyEvidence := mustValue((dispatchUncertainty{Tool: &toolUncertainty{Diagnostic: "acknowledgment lost", Evidence: new(tool.Output)}}).settlement())
	empty := mustValue(DecodeToolSettlement(call, emptyEvidence))
	if empty.Evidence == nil || empty.Evidence.Validate() != nil || empty.Result != nil {
		t.Fatal("present empty evidence was treated as absent or final")
	}
	question := mustValue(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	input := mustValue(DecodeToolSettlement(call, mustValue((toolDispatchResult{InputRequest: &question}).settlement())))
	if input.Outcome != ToolOutcomeInputRequired || input.Result != nil || input.Failure != "" {
		t.Fatal("input request became a final tool result")
	}
	for _, disposition := range []ResultDisposition{ResultSucceeded, ResultFailed, ResultRejected} {
		outcome := mustValue((toolDispatchResult{Completion: &toolCallResult{Disposition: disposition, Output: tool.NewTextOutput("result")}}).settlement())
		observed := mustValue(DecodeToolSettlement(call, outcome))
		if observed.Outcome != ToolOutcome(disposition) || !observed.Outcome.Valid() || observed.Result == nil || observed.Result.ID != call.ID || observed.Result.Name != call.Name || observed.Result.IsError != (disposition != ResultSucceeded) {
			t.Fatal("model-visible result changed its call or disposition")
		}
		if !disposition.Valid() || disposition.String() != string(disposition) {
			t.Fatal("result vocabulary changed meaning")
		}
	}
	if ResultInvalid.Valid() || ResultInvalid.String() != "invalid" || ModelOutcomeInvalid.Valid() || !ModelOutcomeUnknown.Valid() {
		t.Fatal("invalid enum acquired valid evidence")
	}
}

func TestPendingInputBoundaryDoesNotExposeContinuationState(t *testing.T) {
	key := mustValue(run.ParseWaitKey("question"))
	schema := mustValue(jsonschema.For[bool]())
	question := mustValue(run.ParsePayload([]byte(`"Approve?"`)))
	pending := PendingToolInput{processID: testTurn(1).Process, wait: run.Wait{Key: key, Question: question, AnswerSchema: schema, MaxAnswerBytes: tool.MaxInputBytes}}
	for _, value := range []PendingToolInput{{}, {processID: pending.processID, wait: run.Wait{Question: question, AnswerSchema: schema}}, {processID: pending.processID, wait: run.Wait{Key: key}}} {
		if value.Valid() {
			t.Fatal("incomplete question acquired an answer authority")
		}
		if _, err := value.ResponseSignal(mustValue(run.ParseSignalID("answer")), mustValue(run.EncodePayload(true))); !errors.Is(err, ErrInvalidPendingToolInput) {
			t.Fatal("invalid question accepted an answer", err)
		}
	}
	if _, err := pending.ResponseSignal(run.SignalID{}, mustValue(run.EncodePayload(true))); !errors.Is(err, ErrInvalidPendingToolInput) {
		t.Fatal("answer without identity admitted", err)
	}
	for _, response := range []run.Payload{{}, mustValue(run.EncodePayload("not a boolean")), mustValue(run.EncodePayload(strings.Repeat("x", tool.MaxInputBytes)))} {
		if _, err := pending.ResponseSignal(mustValue(run.ParseSignalID("answer")), response); err == nil {
			t.Fatal("malformed or oversized answer admitted")
		}
	}
	if !pending.Prompt().Equal(question) || !pending.ResponseSchema().Equal(schema) {
		t.Fatal("question projection changed the committed Wait")
	}
	answer := mustValue(pending.ResponseSignal(mustValue(run.ParseSignalID("answer")), mustValue(run.EncodePayload(true))))
	if !answer.Valid() || answer.Wait() != key || string(answer.Payload().JSON()) != "true" {
		t.Fatal("answer changed its exact address or value")
	}
}

func TestSparseRoundsRetainProviderOrderAndOnlyCommittedReferences(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	executable := scriptTool{name: "echo", direct: true, invoke: func(_ context.Context, input tool.Invocation) (tool.Result, error) {
		if requestedCall(input) == "uncertain" {
			return tool.Result{}, mustValue(tool.NewCallError(tool.CallErrorConfig{Cause: errors.New("lost confirmation"), Evidence: tool.NewTextOutput("uncertain output")}))
		}
		return tool.Result{Output: tool.NewTextOutput("first output")}, nil
	}}
	program := compileTest(t, runtime, Config{Tools: toolSetTest(t, executable), Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return callResponse(requested("echo", "first"), requested("echo", "uncertain")), nil
	}))})
	handle := startInteraction(t, runtime, program)
	log := awaitLog(t, runtime, handle.ID(), func(log run.Log) bool {
		for _, entry := range log.Entries {
			if result, ok := entry.Record.(run.EffectSettled); ok && result.Outcome.Status() == run.SettlementStatusUnknown {
				return true
			}
		}
		return false
	})
	projection := mustValue(NewHistoryProjection(program))
	rounds := mustValue(projection.SettledResults(log))
	if len(rounds) != 1 || rounds[0].Complete() || rounds[0].CallCount() != 2 || len(rounds[0].Entries()) != 1 || rounds[0].Entries()[0].ToolCallIndex != 0 {
		t.Fatal("missing outcome changed provider indexes or fabricated completion")
	}
	if _, found := rounds[0].Reference(1); !found {
		t.Fatal("unknown outcome lost its committed intent")
	}
	if _, found := rounds[0].Reference(2); found {
		t.Fatal("out-of-range proposal acquired a reference")
	}
	entries := rounds[0].Entries()
	entries[0].Result.Output.Content[0].Text = "changed"
	if rounds[0].Entries()[0].Result.Output.Content[0].Text != "first output" {
		t.Fatal("detached result mutated a round projection")
	}
	if inputs := PendingToolInputs(program, mustValue(log.Inspect())); len(inputs) != 0 {
		t.Fatal("unknown effect acquired an input question")
	}
	inspection := mustValue(log.Inspect())
	process, _ := inspection.Process(handle.ID())
	if len(process.PendingEffects) != 1 {
		t.Fatal("unknown effect missing")
	}
	request := process.PendingEffects[0].Request
	settlement := mustValue(SettleToolResult(program, request, tool.Result{Output: tool.NewTextOutput("confirmed")}, ResultSucceeded))
	if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), settlement); err != nil {
		t.Fatal(err)
	}
	awaitOutput(t, handle)
	before := rounds[0].Digest()
	history := mustValue(runtime.History(t.Context(), handle.ID()))
	completed := mustValue(projection.SettledResults(history))
	fresh := mustValue(mustValue(NewHistoryProjection(program)).SettledResults(history))
	if rounds[0].Complete() || len(rounds[0].Entries()) != 1 || rounds[0].Digest() != before {
		t.Fatal("resolution changed a previously returned sparse round")
	}
	if len(fresh) != 1 || len(completed) != 1 || completed[0].Digest() == before || completed[0].Digest() != fresh[0].Digest() {
		t.Fatal("resolution did not publish the complete round encoding")
	}
	if !completed[0].Complete() || completed[0].Entries()[1].Call.ID != "uncertain" || completed[0].Entries()[1].Reference != request.ID() {
		t.Fatal("resolution created a second logical call or changed provider order")
	}
}

func TestLogProjectionsFilterExactProgramAndRejectInvalidEvidence(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) { return finalResponse("done"), nil })
	program := compileTest(t, runtime, Config{Model: CallModel(model)})
	handle := startInteraction(t, runtime, program)
	awaitOutput(t, handle)
	log := mustValue(runtime.History(t.Context(), handle.ID()))
	different := mustValue(Compile(runtime.Compiler(), Config{Name: program.Descriptor().Name(), Description: program.Descriptor().Description(), MaxModelCalls: run.NewQuota(1), Model: CallModel(model)}))
	if got := mustValue(mustValue(NewHistoryProjection(different)).SettledResults(log)); len(got) != 0 {
		t.Fatal("program name overrode exact binding identity")
	}
	if got := PendingToolInputs(different, mustValue(log.Inspect())); len(got) != 0 {
		t.Fatal("foreign program acquired an input question")
	}
	if got := mustValue(mustValue(NewHistoryProjection(different)).DelegateAttributions(log)); len(got) != 0 {
		t.Fatal("foreign program acquired a delegated child")
	}
	stage := mustValue(workflow.Transform("finish", func(Input) (Output, error) {
		return Output{ModelCalls: 1, ModelResponse: finalResponse("done")}, nil
	}))
	otherStrategy := mustValue(workflow.Compile[Input, Output](runtime.Compiler(), workflow.Config{Name: "test.workflow", Description: "Another strategy with identical Go shapes.", Revision: "finish", Stages: []workflow.Stage{stage}}))
	for _, invalid := range []run.Program[Input, Output]{{}, otherStrategy} {
		if _, err := NewHistoryProjection(invalid); err == nil {
			t.Fatal("non-interaction program acquired a history projection")
		}
	}
	if _, err := (&HistoryProjection{}).SettledResults(log); err == nil {
		t.Fatal("unbound projection acquired settled results")
	}
	broken := mustValue(log.Clone())
	broken.Entries[2].LSN++
	assertProjectionRejection(t, program, broken)
	wrongVariant := mustValue((toolDispatchResult{Completion: &toolCallResult{Disposition: ResultSucceeded, Output: tool.NewTextOutput("wrong result")}}).settlement())
	for _, raw := range []json.RawMessage{[]byte(`{}`), wrongVariant.Payload().JSON()} {
		broken := mustValue(log.Clone())
		for index, entry := range broken.Entries {
			if result, ok := entry.Record.(run.EffectSettled); ok && result.Outcome.Status() == run.SettlementStatusSucceeded {
				result.Outcome = mustValue(run.NewSettlement(run.SettlementStatusSucceeded, mustValue(run.ParsePayload(raw))))
				broken.Entries[index].Record = result
				break
			}
		}
		assertProjectionRejection(t, program, broken)
	}
}

func assertProjectionRejection(t *testing.T, program run.Program[Input, Output], log run.Log) {
	t.Helper()
	projection := mustValue(NewHistoryProjection(program))
	if _, err := projection.SettledResults(log); err == nil {
		t.Fatal("invalid log acquired settled results")
	}
	if _, err := projection.DelegateAttributions(log); err == nil {
		t.Fatal("invalid log acquired delegate attribution")
	}
}

func TestDelegateProjectionDistinguishesAdmissionRejectionAndChildFailure(t *testing.T) {
	for _, rejected := range []bool{true, false} {
		name := "failed child"
		if rejected {
			name = "rejected admission"
		}
		t.Run(name, func(t *testing.T) {
			store := run.NewMemoryStore()
			runtime := conformancetest.Runtime(t, run.Config{Store: store, ProcessAdmitter: run.ProcessAdmitterFunc(func(_ context.Context, admission run.ProcessAdmission) error {
				if rejected && admission.ProcessID().Depth() > 0 {
					return errors.New("delegate admission rejected")
				}
				return nil
			})})
			delegate := compiledDelegate(t, runtime.Compiler(), "worker", func(delegateValue) (delegateValue, error) {
				return delegateValue{}, errors.New("delegate execution failed")
			})
			calls := 0
			program := compileTest(t, runtime, Config{Delegates: []Delegate{delegate}, Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
				calls++
				if calls == 1 {
					return callResponse(chat.ToolCall{ID: "delegation", Name: "worker", Arguments: `{"value":3}`}), nil
				}
				return finalResponse("reported failure"), nil
			}))})
			handle := startInteraction(t, runtime, program)
			awaitOutput(t, handle)
			log := mustValue(runtime.History(t.Context(), handle.ID()))
			rounds := mustValue(mustValue(NewHistoryProjection(program)).SettledResults(log))
			if len(rounds) != 1 || !rounds[0].Complete() || len(rounds[0].Entries()) != 1 || !rounds[0].Entries()[0].Result.IsError {
				t.Fatal("unsuccessful delegate became a successful result")
			}
			entry := rounds[0].Entries()[0]
			attribution := mustValue(mustValue(NewHistoryProjection(program)).DelegateAttributions(log))
			if rejected {
				if entry.Disposition != ResultRejected || len(attribution) != 0 {
					t.Fatal("unstarted delegate acquired a child lifecycle")
				}
			} else if entry.Disposition != ResultFailed || len(attribution) != 1 || !attribution[0].Valid() {
				t.Fatal("failed child lost its admitted lifecycle")
			}
			if !entry.Reference.Valid() {
				t.Fatal("failed child start lost its committed effect identity")
			}
		})
	}
	var missing DelegateAttribution
	if missing.Valid() {
		t.Fatal("empty attribution invented an admitted child")
	}
	if missing.Reference().Valid() {
		t.Fatal("empty attribution invented a child start reference")
	}
}
