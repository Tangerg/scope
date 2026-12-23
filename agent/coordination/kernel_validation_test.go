package coordination

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
	"github.com/Tangerg/scope/jsonschema"
)

func TestConstructionRejectsInvalidDeclarations(t *testing.T) {
	build := conformancetest.Build
	accept := func(run.ChildKey, run.Termination) (bool, error) { return true, nil }
	valid := FirstSuccessConfig{Name: "test.competition", Description: "Race.", MaxCandidates: 1, Accept: accept, Revision: "accept"}
	echo := cleanupChild(build, "test.echo", func(_ context.Context, input string) (string, error) { return input, nil })
	cleaner := cleanupChild(build, "test.cleaner", func(context.Context, CleanupInput[string]) (string, error) { return "", nil })
	for name, compile := range map[string]func() error{
		"deadline name": func() error {
			_, err := CompileDeadline(build, DeadlineConfig{Name: "invalid name", Description: "Wait."})
			return err
		},
		"deadline description": func() error { _, err := CompileDeadline(build, DeadlineConfig{Name: "test.deadline"}); return err },
		"gate name": func() error {
			_, err := CompileInputGate[string, string](build, InputGateConfig{Description: "Ask."})
			return err
		},
		"gate answer bound": func() error {
			_, err := CompileInputGate[string, string](build, InputGateConfig{Name: "test.gate", Description: "Ask.", MaxAnswerBytes: -1})
			return err
		},
		"gate schema of its port": func() error {
			_, err := CompileInputGate[string, int](build, InputGateConfig{Name: "test.gate", Description: "Ask.", AnswerSchema: must(jsonschema.For[string]())})
			return err
		},
		"competition name": func() error {
			config := valid
			config.Name = "invalid name"
			_, err := CompileFirstSuccess(build, config)
			return err
		},
		"competition size": func() error {
			config := valid
			config.MaxCandidates = 0
			_, err := CompileFirstSuccess(build, config)
			return err
		},
		"competition predicate": func() error {
			config := valid
			config.Accept = nil
			_, err := CompileFirstSuccess(build, config)
			return err
		},
		"competition revision": func() error {
			config := valid
			config.Revision = ""
			_, err := CompileFirstSuccess(build, config)
			return err
		},
		"cleanup without a body": func() error {
			_, err := CompileCleanup[string, string](build, CleanupConfig{Name: "test.cleanup", Description: "Clean up.", Cleanup: cleaner, Grace: time.Second})
			return err
		},
		"cleanup without a grace": func() error {
			_, err := CompileCleanup[string, string](build, CleanupConfig{Name: "test.cleanup", Description: "Clean up.", Body: echo, Cleanup: cleaner})
			return err
		},
		"cleanup of another input": func() error {
			_, err := CompileCleanup[string, string](build, CleanupConfig{Name: "test.cleanup", Description: "Clean up.", Body: echo, Cleanup: echo, Grace: time.Second})
			return err
		},
		"cleanup of another port": func() error {
			_, err := CompileCleanup[string, int](build, CleanupConfig{Name: "test.cleanup", Description: "Clean up.", Body: echo, Cleanup: cleaner, Grace: time.Second})
			return err
		},
	} {
		if compile() == nil {
			t.Errorf("%s: an invalid declaration compiled", name)
		}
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

func TestDeadlineKeepsItsInstantAcrossWriters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := run.NewMemoryStore()
		config := DeadlineConfig{Name: "test.deadline_restart", Description: "Keep the deadline across local writer shutdown."}
		original := conformancetest.Runtime(t, run.Config{Store: store})
		deadline := time.Now().Add(time.Hour).UTC()
		handle := must(original.Start(t.Context(), must(CompileDeadline(original.Build(), config)), run.StartRequest[time.Time]{ID: run.StartID{Scope: "test", Key: "deadline"}, Input: deadline}))
		synctest.Wait()
		if err := original.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		replacement := conformancetest.Runtime(t, run.Config{Store: store})
		recovered := must(replacement.Recover(t.Context(), must(CompileDeadline(replacement.Build(), config)), handle.ID()))
		if output := must(must(recovered.Await(t.Context())).Output()); !output.Equal(deadline) || !time.Now().Equal(deadline) {
			t.Fatalf("recovered wait completed at %v for deadline %v", time.Now(), output)
		}
	})
}

func TestDeadlineEndsWithItsInstantOrItsProcess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		runtime := conformancetest.Runtime(t, run.Config{})
		program := must(CompileDeadline(runtime.Build(), DeadlineConfig{Name: "test.deadline", Description: "Wait for one instant."}))
		past := now.Add(-time.Second).UTC()
		if output := must(runtime.Run(t.Context(), program, past)); !output.Equal(past) {
			t.Fatalf("a passed deadline returned %v", output)
		}
		if _, err := runtime.Run(t.Context(), program, time.Time{}); err == nil {
			t.Fatal("an absent deadline was reached")
		}
		handle := must(runtime.Start(t.Context(), program, run.StartRequest[time.Time]{ID: run.StartID{Scope: "timer", Key: "cancel"}, Input: now.Add(time.Hour)}))
		synctest.Wait()
		if err := handle.Cancel(t.Context(), run.Cancellation{Target: handle.ID(), Reason: "cancel before deadline"}); err != nil {
			t.Fatal(err)
		}
		if status := must(handle.Await(t.Context())).Termination().Status(); status != run.StatusCanceled || !time.Now().Equal(now) {
			t.Fatalf("canceled wait ended %s at %v", status, time.Now())
		}
	})
}

func TestCompetitionRestorationRejectsContradictoryPendingState(t *testing.T) {
	build := conformancetest.Build
	candidate := must(CompileDeadline(build, DeadlineConfig{Name: "test.candidate", Description: "Wait."}))
	program := must(CompileFirstSuccess(build, FirstSuccessConfig{Name: "test.competition", Description: "Choose a candidate.", MaxCandidates: 2, Revision: "accept", Accept: func(run.ChildKey, run.Termination) (bool, error) { return true, nil }}))
	definition := program.Definition()
	a := run.ChildSpec{Key: must(run.ParseChildKey("a")), Program: candidate.Ref(), Input: must(run.EncodePayload(time.Now()))}
	b := a
	b.Key = must(run.ParseChildKey("b"))
	for _, candidates := range [][]run.ChildSpec{nil, {a, a}, {a, b, a}} {
		if _, err := definition.Start(must(run.EncodePayload(candidates))); !errors.Is(err, run.ErrInvalidPayload) {
			t.Fatalf("invalid competition candidates: %v", err)
		}
	}
	input := must(run.EncodePayload([]run.ChildSpec{a, b}))
	execution := must(definition.Start(input))
	must(execution.Step(t.Context(), turn(1)))
	conformancetest.CheckRestoreCancellation(t, definition, runtest.RestorePoint(input, must(execution.Snapshot()), turn(1).Process))
	missing := must(run.ParsePayload([]byte(`{"calls":[null,null]}`)))
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input, must(run.NewExecutionState(firstSuccessStateKind, missing)), turn(1).Process)); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("competition restored candidates without obligations", err)
	}
	rejection := child.Rejected(run.NewFailureClassification(run.FailureKindContract, "test.rejected").Failure("start refused"))
	open, exited := child.Unbound(), child.Exited(ended(1))
	for _, sample := range []struct {
		name    string
		state   firstSuccessState
		effects []run.EffectPosition
	}{
		{"no calls", firstSuccessState{Calls: child.NewGroup()}, nil},
		{"fewer calls than candidates", firstSuccessState{Calls: child.NewGroup(open)}, nil},
		{"more calls than candidates", firstSuccessState{Calls: child.NewGroup(open, open, rejection)}, nil},
		{"winner outside the candidates", firstSuccessState{Calls: child.NewGroup(exited, open), Winner: new(uint32(2))}, nil},
		{"open winner", firstSuccessState{Calls: child.NewGroup(exited, open), Winner: new(uint32(1))}, nil},
		{"drained with a winner", firstSuccessState{Calls: child.NewGroup(exited, rejection), Winner: new(uint32(0))}, nil},
		{"drained without a winner", firstSuccessState{Calls: child.NewGroup(rejection, rejection)}, nil},
		{"unrecorded winner", firstSuccessState{Calls: child.NewGroup(exited, open)}, nil},
		{"cancellation without a winner", firstSuccessState{Calls: child.NewGroup(open, open)}, []run.EffectPosition{{Step: 2}}},
	} {
		state := must(run.NewExecutionState(firstSuccessStateKind, sample.state))
		if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input, state, turn(1).Process, sample.effects...)); !errors.Is(err, ErrInvalidExecutionState) {
			t.Errorf("%s: %v", sample.name, err)
		}
	}
}

func TestCompetitionReturnsAllRejectionsAndPropagatesPredicateFailure(t *testing.T) {
	build := conformancetest.Build
	candidate := must(CompileDeadline(build, DeadlineConfig{Name: "test.candidate", Description: "Wait."}))
	input := must(run.EncodePayload([]run.ChildSpec{{Key: must(run.ParseChildKey("candidate")), Program: candidate.Ref(), Input: must(run.EncodePayload(time.Now()))}}))
	cause := errors.New("cannot assess candidate")
	for _, sample := range []struct {
		revision string
		failure  error
	}{{"reject", nil}, {"fail", cause}} {
		program := must(CompileFirstSuccess(build, FirstSuccessConfig{Name: "test.competition", Description: "Assess one candidate.", MaxCandidates: 1, Revision: sample.revision, Accept: func(run.ChildKey, run.Termination) (bool, error) { return false, sample.failure }}))
		execution := must(program.Definition().Start(input))
		must(execution.Step(t.Context(), turn(1)))
		process := must(turn(1).Process.Child(must(run.ParseChildKey("candidate"))))
		transition, err := execution.Step(t.Context(), turn(2, run.Exit{Child: process, Termination: ended("finished")}))
		if sample.failure != nil {
			if !errors.Is(err, cause) || transition.Valid() {
				t.Fatal("predicate failure became candidate rejection", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		output, ok := transition.Output()
		result := must(output.Decode[FirstSuccessResult]())
		if !ok || result.Winner != nil || len(result.Candidates) != 1 {
			t.Fatal("unacceptable result became a winner")
		}
	}
	program := must(CompileFirstSuccess(build, FirstSuccessConfig{Name: "test.rejection", Description: "Retain child start rejection.", MaxCandidates: 1, Revision: "accept", Accept: func(run.ChildKey, run.Termination) (bool, error) {
		t.Fatal("rejected child start reached predicate")
		return true, nil
	}}))
	execution := must(program.Definition().Start(input))
	must(execution.Step(t.Context(), turn(1)))
	failure := run.NewFailureClassification(run.FailureKindContract, "test.rejected").Failure("child start rejected")
	refused := run.StartRejection{Child: must(turn(1).Process.Child(must(run.ParseChildKey("candidate")))), Failure: failure}
	transition := must(execution.Step(t.Context(), turn(2, refused)))
	output, ok := transition.Output()
	result := must(output.Decode[FirstSuccessResult]())
	if !ok || result.Winner != nil || result.Candidates[0].Rejection.Code() != failure.Code() {
		t.Fatal("child start rejection lost its terminal evidence")
	}
}

func TestFirstSuccessJudgesNewExitsInDeclarationOrder(t *testing.T) {
	var judged []string
	program := must(CompileFirstSuccess(conformancetest.Build, FirstSuccessConfig{
		Name: "test.selection", Description: "Select one candidate in each window.", MaxCandidates: 4, Revision: "except-first", Accept: func(key run.ChildKey, _ run.Termination) (bool, error) {
			judged = append(judged, key.String())
			return key.String() != "a", nil
		},
	}))
	var specs []run.ChildSpec
	var children []run.ProcessID
	for _, name := range []string{"a", "b", "c", "d"} {
		key := must(run.ParseChildKey(name))
		specs = append(specs, run.ChildSpec{Key: key, Program: program.Ref(), Input: must(run.EncodePayload([]run.ChildSpec{}))})
		children = append(children, must(turn(1).Process.Child(key)))
	}
	definition := program.Definition()
	input := must(run.EncodePayload(specs))
	execution := must(definition.Start(input))
	must(execution.Step(t.Context(), turn(1)))
	must(execution.Step(t.Context(), turn(2, run.Exit{Child: children[0], Termination: ended("early")})))
	if !slices.Equal(judged, []string{"a"}) {
		t.Fatal("an exit was not judged when it arrived", judged)
	}
	execution = must(definition.Restore(t.Context(), runtest.RestorePoint(input, must(execution.Snapshot()), turn(1).Process)))
	judged = nil
	cancel := must(execution.Step(t.Context(), turn(3,
		run.Exit{Child: children[2], Termination: ended("arrived first")},
		run.Exit{Child: children[1], Termination: ended("declared first")},
	)))
	if cancel.EffectCount() != 1 || !slices.Equal(judged, []string{"b"}) {
		t.Fatalf("after recovery: judged %v, declared %d cancellations", judged, cancel.EffectCount())
	}
	final := must(execution.Step(t.Context(), turn(4, run.Exit{Child: children[3], Termination: ended("late")})))
	payload, complete := final.Output()
	if !complete {
		t.Fatal("the last exit did not complete the competition")
	}
	result := must(payload.Decode[FirstSuccessResult]())
	if result.Winner == nil || *result.Winner != 1 || len(result.Candidates) != len(specs) {
		t.Fatal("tie or drain changed the winner", result)
	}
}

func TestCompetitionAcceptsOnlyItsOpenCandidates(t *testing.T) {
	program := must(CompileFirstSuccess(conformancetest.Build, FirstSuccessConfig{Name: "test.competition", Description: "Bind candidates.", MaxCandidates: 2, Revision: "accept", Accept: func(run.ChildKey, run.Termination) (bool, error) { return false, nil }}))
	a := run.ChildSpec{Key: must(run.ParseChildKey("a")), Program: program.Ref(), Input: must(run.EncodePayload([]run.ChildSpec{}))}
	b := a
	b.Key = must(run.ParseChildKey("b"))
	input := must(run.EncodePayload([]run.ChildSpec{a, b}))
	processA := must(turn(1).Process.Child(a.Key))
	state := must(run.NewExecutionState(firstSuccessStateKind, firstSuccessState{Calls: child.NewGroup(child.Exited(ended("done")), child.Unbound())}))
	for name, message := range map[string]run.Message{
		"a second exit":       run.Exit{Child: processA, Termination: ended("again")},
		"another parent":      run.Exit{Child: must(run.ParseProcessID("another/b")), Termination: ended("done")},
		"an unknown child":    run.Exit{Child: must(run.ParseProcessID("coordination-test/foreign")), Termination: ended("done")},
		"an unasked receipt":  run.Completion{Effect: turn(2).EffectID(0), Outcome: settled(struct{}{})},
		"a rejected finisher": run.StartRejection{Child: processA, Failure: run.NewFailureClassification(run.FailureKindContract, "test.rejected").Failure("refused")},
	} {
		execution := must(program.Definition().Restore(t.Context(), runtest.RestorePoint(input, state, turn(1).Process)))
		if _, err := execution.Step(t.Context(), turn(3, message)); !errors.Is(err, ErrInvalidProtocol) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestFirstSuccessRestoreKeepsAnAcceptedWinnerThroughDrain(t *testing.T) {
	build := conformancetest.Build
	candidate := must(CompileDeadline(build, DeadlineConfig{Name: "test.candidate", Description: "Wait."}))
	program := must(CompileFirstSuccess(build, FirstSuccessConfig{Name: "test.competition", Description: "Choose a positive result.",
		MaxCandidates: 3, Revision: "positive", Accept: func(_ run.ChildKey, outcome run.Termination) (bool, error) {
			payload, _ := outcome.Output()
			value, err := payload.Decode[int]()
			return value > 0, err
		},
	}))
	definition := program.Definition()
	parent := turn(1).Process
	var candidates []run.ChildSpec
	var processes []run.ProcessID
	for _, name := range []string{"a", "b", "c"} {
		key := must(run.ParseChildKey(name))
		candidates = append(candidates, run.ChildSpec{Key: key, Program: candidate.Ref(), Input: must(run.EncodePayload(time.Unix(0, 0).UTC()))})
		processes = append(processes, must(parent.Child(key)))
	}
	input := must(run.EncodePayload(candidates))
	execution := must(definition.Start(input))
	must(execution.Step(t.Context(), turn(1)))
	won := must(execution.Step(t.Context(), turn(2, run.Exit{Child: processes[1], Termination: ended(1)})))
	cancellations := []run.Effect{
		must(run.NewChildCancelEffect(processes[0], competitionLostReason)),
		must(run.NewChildCancelEffect(processes[2], competitionLostReason)),
	}
	if !slices.EqualFunc(won.Effects(), cancellations, run.Effect.Equal) {
		t.Fatalf("winning declared %d effects, want the cancellation of every open candidate", won.EffectCount())
	}
	receipts := []run.EffectPosition{turn(2).EffectID(0).Position(), turn(2).EffectID(1).Position()}
	drain := func(value int) firstSuccessState {
		restored := must(definition.Restore(t.Context(), runtest.RestorePoint(input, must(execution.Snapshot()), parent, receipts...)))
		waiting := must(restored.Step(t.Context(), turn(3,
			run.Completion{Effect: turn(2).EffectID(0), Outcome: settled(struct{}{})},
			run.Exit{Child: processes[0], Termination: ended(value)},
		)))
		if waiting.Kind() != run.TransitionKindYield || waiting.EffectCount() != 0 {
			t.Fatal("a late exit reopened or finished the competition")
		}
		snapshot := must(restored.Snapshot())
		resumed := must(definition.Restore(t.Context(), runtest.RestorePoint(input, snapshot, parent, receipts[1])))
		transition := must(resumed.Step(t.Context(), turn(4, run.Exit{Child: processes[2], Termination: ended(-1)})))
		output, ok := transition.Output()
		if !ok {
			t.Fatal("drained competition did not complete")
		}
		result := must(output.Decode[FirstSuccessResult]())
		if result.Winner == nil || *result.Winner != 1 {
			t.Fatalf("later exit displaced the original winner: %+v", result)
		}
		return must(snapshot.Payload().Decode[firstSuccessState]())
	}
	drain(2)
	state := drain(-1)
	for _, test := range []struct {
		name   string
		mutate func(*firstSuccessState)
	}{
		{"declined winner", func(s *firstSuccessState) { s.Winner = new(uint32(0)) }},
		{"missing winner", func(s *firstSuccessState) { s.Winner = nil }},
		{"undecodable winning result", func(s *firstSuccessState) {
			s.Calls = child.NewGroup(s.Calls.Member(0), child.Exited(ended("invalid")), s.Calls.Member(2))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := state
			test.mutate(&s)
			if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input, must(run.NewExecutionState(firstSuccessStateKind, s)), parent)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("competition accepted a state inconsistent with its predicate: %v", err)
			}
		})
	}
}
