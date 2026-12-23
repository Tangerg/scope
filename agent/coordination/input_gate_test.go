package coordination

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
	"github.com/Tangerg/scope/jsonschema"
)

func TestInputGateDeclaresLocalWaitWithoutHandshake(t *testing.T) {
	program := must(CompileInputGate[string, string](conformancetest.Build, InputGateConfig{Name: "test.input", Description: "Ask one question.", MaxAnswerBytes: 16}))
	input := must(run.EncodePayload("question"))
	definition := program.Definition()
	execution := must(definition.Start(input))
	transition := must(execution.Step(t.Context(), turn(1)))
	if transition.Kind() != run.TransitionKindYield || transition.EffectCount() != 0 || len(transition.Waits()) != 1 {
		t.Fatalf("wait requires extra lifecycle: %+v", transition)
	}
	state := must(execution.Snapshot())
	key := transition.Waits()[0].Key
	signal := must(run.NewSignal(run.SignalConfig{ID: must(run.ParseSignalID("answer")), Wait: key, Payload: must(run.EncodePayload("yes"))}))
	runtest.RunDefinitionConformance(t, runtest.DefinitionConformanceConfig{Definition: definition, Input: input, InitialTurn: turn(1), FollowingTurns: []run.Turn{turn(2, signal)}, RestoredCases: []runtest.ExecutionConformanceCase{{Name: "local wait", Point: runtest.RestorePoint(input, state, turn(1).Process), Turn: turn(2, signal)}}})
}

func TestInputGateAnswerIsSchemaCheckedAndStableAcrossRecovery(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store, CheckpointInterval: 1})
	config := InputGateConfig{Name: "test.input", Description: "Ask one question.", MaxAnswerBytes: 16}
	program := must(CompileInputGate[string, string](runtime.Build(), config))
	handle := must(runtime.Start(t.Context(), program, run.StartRequest[string]{ID: run.StartID{Scope: "test", Key: t.Name()}, Input: "question"}))
	wait := waitFor(t, runtime, handle.ID())
	if err := handle.Answer(t.Context(), wait.Key, 42); !errors.Is(err, run.ErrSignalRejected) {
		t.Fatalf("wrong answer admitted: %v", err)
	}
	if err := runtime.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	recoveredRuntime := conformancetest.Runtime(t, run.Config{Store: store})
	recoveredProgram := must(CompileInputGate[string, string](recoveredRuntime.Build(), config))
	recovered := must(recoveredRuntime.Recover(t.Context(), recoveredProgram, handle.ID()))
	if restored := waitFor(t, recoveredRuntime, recovered.ID()); restored.Key != wait.Key {
		t.Fatal("recovery changed question identity")
	}
	if err := recovered.Answer(t.Context(), wait.Key, "yes"); err != nil {
		t.Fatal(err)
	}
	result := must(recovered.Await(t.Context()))
	answer := must(result.Output())
	if answer != "yes" {
		t.Fatalf("answer=%+v", answer)
	}
}

func TestInputGateRejectsUnaddressedMessages(t *testing.T) {
	program := must(CompileInputGate[string, string](conformancetest.Build, InputGateConfig{Name: "test.gate", Description: "Ask once."}))
	definition := program.Definition()
	question := must(run.EncodePayload("question"))
	execution := must(definition.Start(question))
	key := must(run.ParseWaitKey(inputGateWaitKey))
	answer := must(run.NewSignal(run.SignalConfig{ID: must(run.ParseSignalID("answer")), Wait: key, Payload: must(run.EncodePayload("yes"))}))
	if transition, err := execution.Step(t.Context(), turn(1, answer)); transition.Valid() || !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("premature answer advanced the gate: %v, %v", transition, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := execution.Step(ctx, turn(1)); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled gate advanced", err)
	}
	if waits := must(execution.Step(t.Context(), turn(1))).Waits(); len(waits) != 1 || !waits[0].Question.Equal(question) {
		t.Fatal("rejected initial turn changed the request", waits)
	}
	waiting := runtest.RestorePoint(question, must(execution.Snapshot()), turn(1).Process)
	wrong := must(run.NewSignal(run.SignalConfig{ID: answer.ID(), Wait: must(run.ParseWaitKey("other")), Payload: answer.Payload()}))
	for _, messages := range [][]run.Message{nil, {wrong}, {answer, answer}, {run.Completion{Effect: turn(1).EffectID(0), Outcome: settled("yes")}}} {
		restored := must(definition.Restore(t.Context(), waiting))
		if transition, err := restored.Step(t.Context(), turn(2, messages...)); transition.Valid() || !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("unaddressed answer advanced the gate: %v, %v", transition, err)
		}
	}
	completed := must(execution.Step(t.Context(), turn(2, answer)))
	output, present := completed.Output()
	if !present || !output.Equal(answer.Payload()) {
		t.Fatal("completion changed the admitted answer")
	}
	conformancetest.CheckRestoreCancellation(t, definition, waiting)
	for _, raw := range []string{`null`, `"waiting"`, `{"request":"question"}`} {
		point := waiting
		point.State = must(run.NewExecutionState(inputGateStateKind, must(run.ParsePayload([]byte(raw)))))
		if _, err := definition.Restore(t.Context(), point); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatalf("invalid gate state lost its owning classification: %s, %v", raw, err)
		}
	}
}

func TestInputGatePublishesAnExplicitNullQuestion(t *testing.T) {
	schema := must(jsonschema.Parse([]byte(`{"type":["string","null"]}`)))
	gate := must(CompileInputGate[run.Payload, run.Payload](conformancetest.Build, InputGateConfig{Name: "test.null_question", Description: "Ask a nullable question.", RequestSchema: schema, AnswerSchema: schema}))
	question := must(run.EncodePayload((*string)(nil)))
	execution := must(gate.Definition().Start(question))
	waits := must(execution.Step(t.Context(), turn(1))).Waits()
	if len(waits) != 1 || !waits[0].Question.Equal(question) {
		t.Fatal("explicit null question was treated as a missing one")
	}
	state := must(execution.Snapshot())
	if _, err := gate.Definition().Restore(t.Context(), runtest.RestorePoint(question, state, turn(1).Process, turn(1).EffectID(0).Position())); !errors.Is(err, ErrInvalidExecutionState) {
		t.Error("a wait-only input gate acquired an effect", err)
	}
}

func TestInputGateValidatesAnswerLimitAtCompilation(t *testing.T) {
	schema := must(jsonschema.For[string]())
	for _, maximum := range []int{-1, 0, 1, run.MaxPayloadBytes, run.MaxPayloadBytes + 1} {
		program, err := CompileInputGate[string, string](conformancetest.Build, InputGateConfig{
			Name: "test.input_limit", Description: "Admit only deliverable answers.",
			MaxAnswerBytes: maximum,
		})
		valid := maximum >= 0 && maximum <= run.MaxPayloadBytes
		if valid && (err != nil || !program.Descriptor().OutputSchema().Equal(schema)) {
			t.Fatalf("valid answer limit %d: %v", maximum, err)
		}
		if !valid && !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("invalid answer limit %d passed compilation: %v", maximum, err)
		}
	}
}

func TestInputGateAdmittedMaximumAnswerCompletes(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	program := must(CompileInputGate[string, string](runtime.Build(), InputGateConfig{
		Name: "test.input_maximum", Description: "Return the admitted answer without another envelope.",
		MaxAnswerBytes: inputGateTestAnswerBytes,
	}))
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	handle := must(runtime.Start(ctx, program, run.StartRequest[string]{ID: run.StartID{Scope: "test", Key: t.Name()}, Input: "question"}))
	wait := waitFor(t, runtime, handle.ID())
	answer := strings.Repeat("a", inputGateTestAnswerBytes-2)
	payload := must(run.EncodePayload(answer))
	signal := must(run.NewSignal(run.SignalConfig{ID: must(run.ParseSignalID("delivery-specific-identity")), Wait: wait.Key, Payload: payload}))
	if accepted, err := handle.DeliverSignals(ctx, signal); !accepted || err != nil {
		t.Fatalf("maximum answer admission: accepted=%v error=%v", accepted, err)
	}
	result := must(handle.Await(ctx))
	output, err := result.Output()
	if err != nil || output != answer {
		t.Fatalf("admitted maximum answer was not delivered: status=%s error=%v", result.Termination().Status(), err)
	}
	if confirmed, err := runtime.Answered(ctx, handle.ID(), wait.Key, payload); !confirmed || err != nil {
		t.Fatalf("completion lost its admitted identity: confirmed=%v error=%v", confirmed, err)
	}
}
