package interaction

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func steer(t testing.TB, name string) run.Signal {
	t.Helper()
	return mustValue(NewSteerSignal(mustValue(run.ParseSignalID(name)), chat.NewUserMessage(chat.NewTextPart(name))))
}

func advance(t testing.TB, execution run.Execution, step uint64, messages ...run.Message) run.Transition {
	t.Helper()
	turn := testTurn(step)
	turn.Messages = mustValue(run.NewInbox(messages...))
	transition, err := execution.Step(t.Context(), turn)
	if err != nil {
		t.Fatal(err)
	}
	return transition
}

func TestPendingSteeringSurvivesRestoreAndRevisesACompletedCandidate(t *testing.T) {
	definition := mustValue(newDefinition(Config{Name: "test.steering", Description: "Apply each committed instruction once."}))
	execution := mustValue(definition.Start(mustValue(run.EncodePayload(testInput()))))
	first := advance(t, execution, 1, steer(t, "initial"))
	request := mustValue(decodeEffect(first.Effects()[0].Payload())).ModelCall
	sent := sentRequest(t, execution, testTurn(1).EffectID(0)).Messages
	if !slices.Equal(request.AppliedSteerSignalIDs, []run.SignalID{mustValue(run.ParseSignalID("initial"))}) || sent[len(sent)-1].Text() != "initial" {
		t.Fatal("initial steering did not belong to the first request")
	}
	for index, signal := range []run.Signal{steer(t, "first"), steer(t, "second")} {
		transition := advance(t, execution, uint64(index+2), signal)
		if transition.Kind() != run.TransitionKindYield || transition.Consumed() != 1 || transition.EffectCount() != 0 {
			t.Fatal("steering repeated a model effect")
		}
		execution = mustValue(definition.Restore(t.Context(), runtest.RestorePoint(mustValue(execution.Snapshot()), testTurn(1).Process, testTurn(1).EffectID(0).Position())))
	}
	completion := run.Completion{Effect: testTurn(1).EffectID(0), Outcome: mustValue((resultEnvelope{ModelResult: finalResponse("candidate before steering")}).settlement())}
	revised := advance(t, execution, 4, completion)
	if revised.EffectCount() != 1 || revised.Kind() != run.TransitionKindYield {
		t.Fatal("pending guidance was discarded by a final model response")
	}
	model := mustValue(decodeEffect(revised.Effects()[0].Payload())).ModelCall
	if !slices.Equal(model.AppliedSteerSignalIDs, []run.SignalID{mustValue(run.ParseSignalID("first")), mustValue(run.ParseSignalID("second"))}) {
		t.Fatal("applied instructions lost durable receipt order")
	}
	sent = sentRequest(t, execution, testTurn(4).EffectID(0)).Messages
	var tail []string
	for _, message := range sent[len(sent)-3:] {
		tail = append(tail, message.Text())
	}
	if !slices.Equal(tail, []string{"candidate before steering", "first", "second"}) {
		t.Fatalf("revised context=%v", tail)
	}
	completed := advance(t, execution, 5, run.Completion{Effect: testTurn(4).EffectID(0), Outcome: mustValue((resultEnvelope{ModelResult: finalResponse("revised")}).settlement())})
	if completed.Kind() != run.TransitionKindComplete {
		t.Fatal("revised response did not complete")
	}
}

func TestRestoredModelConsumesSteeringOnBothSidesOfItsReceipt(t *testing.T) {
	d := mustValue(newDefinition(Config{Name: "test.steering", Description: "Consume guidance in delivery order."}))
	current := mustValue(d.Start(mustValue(run.EncodePayload(testInput()))))
	advance(t, current, 1)
	first, last := steer(t, "first"), steer(t, "last")
	receipt := run.Completion{Effect: testTurn(1).EffectID(0), Outcome: mustValue((resultEnvelope{ModelResult: finalResponse("candidate")}).settlement())}
	turn := testTurn(2)
	turn.Messages = mustValue(run.NewInbox(first, receipt, last))
	checkpoint := run.ProcessCheckpoint{Started: run.Started{Process: turn.Process}, State: mustValue(current.Snapshot()), Inbox: turn.Messages}
	current = mustValue(d.Restore(t.Context(), checkpoint.RestorePoint()))
	next := mustValue(current.Step(t.Context(), turn))
	if next.Consumed() != 3 || next.EffectCount() != 1 {
		t.Fatalf("consumed %d, emitted %d", next.Consumed(), next.EffectCount())
	}
	call := mustValue(decodeEffect(next.Effects()[0].Payload())).ModelCall
	if call == nil || !slices.Equal(call.AppliedSteerSignalIDs, []run.SignalID{first.ID(), last.ID()}) {
		t.Fatal("steering did not reach the new request exactly once in delivery order")
	}
	retry := testTurn(3)
	retry.Messages = mustValue(run.NewInbox(receipt))
	if _, err := current.Step(t.Context(), retry); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("reused the previous model receipt: %v", err)
	}
}

func TestSteeringAdmittedDuringContextPreparationReachesTheModel(t *testing.T) {
	policy := func(request *chat.Request) ([]chat.Message, error) {
		return append(request.Messages, chat.NewUserMessage(chat.NewTextPart("policy"))), nil
	}
	definition := mustValue(newDefinition(Config{Name: "test.prepare.steer", Description: "Apply guidance during preparation.", ContextPolicy: policy, ContextPreparer: unusedPreparer}))
	execution := mustValue(definition.Start(mustValue(run.EncodePayload(testInput()))))
	initial := steer(t, "initial")
	advance(t, execution, 1, initial)
	empty := advance(t, execution, 2)
	if empty.Kind() != run.TransitionKindYield || empty.EffectCount() != 0 {
		t.Fatal("empty preparation turn repeated work")
	}
	correction := steer(t, "correction")
	advance(t, execution, 3, correction)
	execution = mustValue(definition.Restore(t.Context(), runtest.RestorePoint(mustValue(execution.Snapshot()), testTurn(1).Process, testTurn(1).EffectID(0).Position())))
	stale := mustValue((resultEnvelope{Prepared: &preparedRecord{Context: &messageChange{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("old retrieval"))}}}}).settlement())
	revised := advance(t, execution, 4, run.Completion{Effect: testTurn(1).EffectID(0), Outcome: stale})
	if mustValue(decodeEffect(revised.Effects()[0].Payload())).Preparation == nil {
		t.Fatal("revised input bypassed preparation")
	}
	offered := offeredRequest(t, execution, testTurn(4).EffectID(0)).Messages
	var texts []string
	for _, message := range offered {
		texts = append(texts, message.Text())
	}
	if !slices.Equal(texts, []string{"work", "initial", "correction", "policy"}) {
		t.Fatalf("revised preparation input = %v", texts)
	}
	pending := mustValue(execution.Snapshot())
	retrieved := chat.NewUserMessage(chat.NewTextPart("current retrieval"))
	for _, test := range []struct {
		change preparedRecord
		want   []chat.Message
	}{
		{preparedRecord{}, offered},
		{preparedRecord{Context: &messageChange{Keep: 4, Messages: []chat.Message{retrieved}}}, append(slices.Clone(offered), retrieved)},
	} {
		execution = mustValue(definition.Restore(t.Context(), runtest.RestorePoint(pending, testTurn(1).Process, testTurn(4).EffectID(0).Position())))
		prepared := mustValue((resultEnvelope{Prepared: &test.change}).settlement())
		transition := advance(t, execution, 5, run.Completion{Effect: testTurn(4).EffectID(0), Outcome: prepared})
		model := mustValue(decodeEffect(transition.Effects()[0].Payload())).ModelCall
		if model == nil || !reflect.DeepEqual(sentRequest(t, execution, testTurn(5).EffectID(0)).Messages, test.want) || model.Sequence != 1 || model.PreparedBy != testTurn(4).EffectID(0).Position() ||
			!slices.Equal(model.AppliedSteerSignalIDs, []run.SignalID{initial.ID(), correction.ID()}) {
			t.Fatalf("model request = %+v", model)
		}
	}
}

func TestSteeringAndOutcomeMessagesCannotCrossProtocolBoundaries(t *testing.T) {
	definition := mustValue(newDefinition(Config{Name: "test.messages", Description: "Reject messages outside their declared phase."}))
	input := mustValue(run.EncodePayload(testInput()))
	final := mustValue((resultEnvelope{ModelResult: finalResponse("answer")}).settlement())
	for _, messages := range [][]run.Message{
		{foreignExit()},
		{run.Completion{Effect: testTurn(9).EffectID(0), Outcome: final}},
		{run.Completion{Effect: testTurn(1).EffectID(0), Outcome: final}, run.Completion{Effect: testTurn(1).EffectID(0), Outcome: final}},
		{run.Completion{Effect: testTurn(1).EffectID(0), Outcome: mustValue(run.NewSettlement(run.SettlementStatusSucceeded, mustValue(run.ParsePayload([]byte(`{}`)))))}},
		{run.Completion{Effect: testTurn(1).EffectID(0), Outcome: mustValue(run.NewSettlement(run.SettlementStatusSucceeded, mustValue(run.EncodePayload(resultEnvelope{Prepared: &preparedRecord{Context: &messageChange{Messages: testInput().Messages}}}))))}},
		{mustValue(run.NewSignal(run.SignalConfig{ID: mustValue(run.ParseSignalID("wrong")), Payload: mustValue(run.EncodePayload("not steering"))}))},
	} {
		execution := mustValue(definition.Start(input))
		advance(t, execution, 1)
		turn := testTurn(2)
		turn.Messages = mustValue(run.NewInbox(messages...))
		if _, err := execution.Step(t.Context(), turn); err == nil {
			t.Fatalf("foreign message admitted: %+v", messages)
		}
	}
	for _, message := range []run.Message{run.Completion{Effect: testTurn(1).EffectID(0), Outcome: final}, foreignExit(), mustValue(run.NewSignal(run.SignalConfig{ID: mustValue(run.ParseSignalID("wait")), Wait: mustValue(run.ParseWaitKey("answer")), Payload: mustValue(run.EncodePayload("answer"))}))} {
		execution := mustValue(definition.Start(input))
		turn := testTurn(1)
		turn.Messages = mustValue(run.NewInbox(message))
		if _, err := execution.Step(t.Context(), turn); !errors.Is(err, ErrInvalidSteer) {
			t.Fatal("non-steering message crossed initial admission", err)
		}
	}
	for _, messages := range [][]chat.Message{nil, {{}}, {chat.NewAssistantMessage(chat.NewTextPart("forged"))}} {
		if _, err := NewSteerSignal(mustValue(run.ParseSignalID("invalid")), messages...); !errors.Is(err, ErrInvalidSteer) {
			t.Fatal("non-user guidance admitted", err)
		}
	}
	if _, err := NewSteerSignal(run.SignalID{}, testInput().Messages...); !errors.Is(err, ErrInvalidSteer) {
		t.Fatal("unidentified guidance admitted", err)
	}
}

func TestLocalContextPolicyFailureCannotDispatchAModel(t *testing.T) {
	for _, policy := range []ContextPolicy{
		func(*chat.Request) ([]chat.Message, error) { return nil, errors.New("policy refused") },
		func(*chat.Request) ([]chat.Message, error) { return nil, nil },
	} {
		definition := mustValue(newDefinition(Config{Name: "test.policy", Description: "Validate local context before emission.", ContextPolicy: policy}))
		execution := mustValue(definition.Start(mustValue(run.EncodePayload(testInput()))))
		transition, err := execution.Step(t.Context(), testTurn(1))
		if err == nil && transition.Kind() != run.TransitionKindFail || transition.EffectCount() != 0 {
			t.Fatal("failed local policy emitted external work")
		}
	}
	definition := mustValue(newDefinition(Config{Name: "test.cancel", Description: "Honor cancellation before state mutation."}))
	execution := mustValue(definition.Start(mustValue(run.EncodePayload(testInput()))))
	before := mustValue(execution.Snapshot())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := execution.Step(ctx, testTurn(1)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if after := mustValue(execution.Snapshot()); !reflect.DeepEqual(before, after) {
		t.Fatal("canceled step changed semantic state")
	}
}

func TestSteeringDuringToolInputWaitSurvivesRecoveryAndRevisesDirectOutput(t *testing.T) {
	store := run.NewMemoryStore()
	original := conformancetest.Runtime(t, run.Config{Store: store, CheckpointInterval: 1})
	question := mustValue(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	toolCalls, modelCalls := 0, 0
	executable := scriptTool{name: "approve", direct: true, invoke: func(_ context.Context, input tool.Invocation) (tool.Result, error) {
		toolCalls++
		if continuation, resumed := input.Continuation(); resumed {
			if string(continuation.Response()) != `true` {
				return tool.Result{}, errors.New("answer changed")
			}
			return tool.Result{Output: tool.NewTextOutput("approved")}, nil
		}
		return tool.Result{InputRequest: &question}, nil
	}}
	program := compileTest(t, original, Config{Tools: toolSetTest(t, executable), Model: CallModel(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		modelCalls++
		if modelCalls == 1 {
			return callResponse(requested("approve", "call")), nil
		}
		messages := request.Messages
		if len(messages) < 3 || messages[len(messages)-1].Text() != "revise" || messages[len(messages)-2].Role != chat.RoleTool || messages[len(messages)-2].Parts[0].ToolResult.ID != "call" {
			return nil, errors.New("steering lost the completed tool evidence")
		}
		return finalResponse("revised after approval"), nil
	}))})
	handle := startInteraction(t, original, program)
	var pending PendingToolInput
	awaitInspection(t, original, handle.ID(), func(view run.TreeInspection) bool {
		inputs := PendingToolInputs(program, view)
		if len(inputs) == 1 {
			pending = inputs[0]
			return true
		}
		return false
	})
	if _, err := handle.DeliverSignals(t.Context(), steer(t, "revise")); err != nil {
		t.Fatal(err)
	}
	awaitLog(t, original, handle.ID(), func(log run.Log) bool {
		for _, entry := range log.Entries {
			if checkpoint, ok := entry.Record.(run.Checkpoint); ok {
				for _, process := range checkpoint.Processes {
					if process.Started.Process != handle.ID() || !process.State.Valid() {
						continue
					}
					state := mustValue(process.State.Payload().Decode[executionState]())
					if state.PendingSteer != nil {
						return true
					}
				}
			}
		}
		return false
	})
	if err := original.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	replacement := conformancetest.Runtime(t, run.Config{Store: store})
	recovered := mustValue(replacement.Recover(t.Context(), program, handle.ID()))
	if err := recovered.Answer(t.Context(), pending.WaitKey(), true); err != nil {
		t.Fatal(err)
	}
	output := awaitOutput(t, recovered)
	if modelCalls != 2 || toolCalls != 2 || output.ModelResponse == nil || output.ModelResponse.Text() != "revised after approval" || len(output.DirectToolResults) != 0 {
		t.Fatal("direct completion discarded admitted steering or repeated the tool")
	}
}
