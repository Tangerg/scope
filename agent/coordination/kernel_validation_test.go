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

func TestCoordinationConstructionRejectsInvalidNamesSchemasAndLimits(t *testing.T) {
	compiler := conformancetest.Compiler(t)
	schema := require(jsonschema.For[string]())
	for _, config := range []Config{
		{Name: "invalid name", Description: "Wait.", Policy: Deadline{}},
		{Name: "test.deadline", Policy: Deadline{}},
		{Name: "test.gate", Description: "Ask.", Policy: InputGate{AnswerSchema: schema}},
		{Name: "test.gate", Description: "Ask.", Policy: InputGate{RequestSchema: schema, AnswerSchema: schema, MaxAnswerBytes: -1}},
		{Name: "invalid name", Description: "Race.", Policy: FirstSuccess{MaxCandidates: 1, Revision: "accept", Accept: func(run.ChildKey, run.Termination) (bool, error) { return true, nil }}},
	} {
		if _, err := Compile[run.Payload, run.Payload](compiler, config); err == nil {
			t.Fatalf("invalid construction admitted: %+v", config)
		}
	}
}

func TestInputGateRejectsUnaddressedMessages(t *testing.T) {
	schema := require(jsonschema.For[string]())
	program := require(Compile[string, string](conformancetest.Compiler(t), Config{Name: "test.gate", Description: "Ask once.", Policy: InputGate{RequestSchema: schema, AnswerSchema: schema}}))
	definition := program.Definition()
	execution := require(definition.Start(require(run.EncodePayload("question"))))
	initial := require(execution.Snapshot())
	key := require(run.ParseWaitKey(inputGateWaitKey))
	answer := require(run.NewSignal(run.SignalConfig{ID: require(run.ParseSignalID("answer")), Wait: key, Payload: require(run.EncodePayload("yes"))}))
	if transition, err := execution.Step(t.Context(), turn(1, answer)); transition.Valid() || !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("premature answer advanced the gate: %v, %v", transition, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := execution.Step(ctx, turn(1)); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled gate advanced", err)
	}
	if after := require(execution.Snapshot()); !initial.Payload().Equal(after.Payload()) {
		t.Fatal("rejected initial turn changed the request")
	}
	require(execution.Step(t.Context(), turn(1)))
	waiting := require(execution.Snapshot())
	wrong := require(run.NewSignal(run.SignalConfig{ID: answer.ID(), Wait: require(run.ParseWaitKey("other")), Payload: answer.Payload()}))
	for _, messages := range [][]run.Message{nil, {wrong}, {answer, answer}, {run.Completion{Effect: turn(1).EffectID(0), Outcome: settled("yes")}}} {
		restored := require(definition.Restore(t.Context(), run.RestorePoint{State: waiting}))
		if transition, err := restored.Step(t.Context(), turn(2, messages...)); transition.Valid() || !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("unaddressed answer advanced the gate: %v, %v", transition, err)
		}
		if after := require(restored.Snapshot()); !waiting.Payload().Equal(after.Payload()) {
			t.Fatal("rejected answer changed the published wait")
		}
	}
	completed := require(execution.Step(t.Context(), turn(2, answer)))
	output, present := completed.Output()
	if !present || !output.Equal(answer.Payload()) {
		t.Fatal("completion changed the admitted answer")
	}
	conformancetest.CheckRestoreCancellation(t, definition, run.RestorePoint{State: waiting})
	for _, raw := range []string{`null`, `{"request":42}`, `{"phase":"unknown"}`, `{"phase":"waiting","request":42}`, `{"phase":"completed","request":"question"}`} {
		state := require(run.NewExecutionState(inputGateStateKind, require(run.ParsePayload([]byte(raw)))))
		if _, err := definition.Restore(t.Context(), run.RestorePoint{State: state}); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatalf("invalid gate state lost its owning classification: %s, %v", raw, err)
		}
	}
}

func TestDeadlineValidatesRestoredStateAndExactTimerCompletion(t *testing.T) {
	program := require(Compile[time.Time, time.Time](conformancetest.Compiler(t), Config{Name: "test.deadline", Description: "Wait for one absolute instant.", Policy: Deadline{}}))
	definition := program.Definition()
	deadline := time.Date(2027, time.January, 2, 3, 4, 5, 0, time.UTC)
	for _, value := range []any{time.Time{}, 42, "not a date"} {
		if _, err := definition.Start(require(run.EncodePayload(value))); err == nil {
			t.Fatalf("invalid deadline accepted: %v", value)
		}
	}
	execution := require(definition.Start(require(run.EncodePayload(deadline))))
	initial := require(execution.Snapshot())
	external := require(run.NewSignal(run.SignalConfig{ID: require(run.ParseSignalID("external")), Payload: require(run.EncodePayload("unexpected"))}))
	if _, err := execution.Step(t.Context(), turn(1, external)); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatal("deadline accepted external input", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := execution.Step(ctx, turn(1)); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled timer preparation advanced", err)
	}
	if after := require(execution.Snapshot()); !initial.Payload().Equal(after.Payload()) {
		t.Fatal("rejected preparation changed the deadline")
	}
	first := require(execution.Step(t.Context(), turn(1)))
	if first.EffectCount() != 1 || first.Kind() != run.TransitionKindYield {
		t.Fatal("deadline did not prepare one timer")
	}
	waiting := require(runtest.RestorePoint(require(execution.Snapshot()), turn(1).EffectID(0)))
	if !initial.Payload().Equal(waiting.State.Payload()) {
		t.Fatal("timer identity leaked into deadline snapshot")
	}
	for _, effects := range [][]run.EffectID{{turn(2).EffectID(0)}, {turn(1).EffectID(1)}, {turn(1).EffectID(0), turn(1).EffectID(1)}} {
		if _, err := definition.Restore(t.Context(), require(runtest.RestorePoint(waiting.State, effects...))); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatalf("invalid timer identity %v: %v", effects, err)
		}
	}
	conformancetest.CheckRestoreCancellation(t, definition, waiting)
	for _, raw := range []string{
		`{}`, `{"timer":{}}`, `{"deadline":"2027-01-02T03:04:05Z","phase":"ready"}`,
		`{"deadline":"2027-01-02T03:04:05Z","timer":"coordination-test/1/1"}`,
	} {
		state := require(run.NewExecutionState(deadlineStateKind, require(run.ParsePayload([]byte(raw)))))
		if _, err := definition.Restore(t.Context(), run.RestorePoint{State: state}); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatalf("invalid deadline state admitted: %s, %v", raw, err)
		}
	}
	for _, messages := range [][]run.Message{
		nil, {external}, {run.Completion{Effect: turn(1).EffectID(1), Outcome: settled(timerReached{})}},
		{run.Completion{Effect: turn(1).EffectID(0), Outcome: settled("not a reached receipt")}},
	} {
		restored := require(definition.Restore(t.Context(), waiting))
		if transition, err := restored.Step(t.Context(), turn(2, messages...)); transition.Valid() || !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("unrelated timer evidence advanced: %v, %v", transition, err)
		}
	}
	failed := require(definition.Restore(t.Context(), waiting))
	failure := require(failed.Step(t.Context(), turn(2, run.Completion{Effect: turn(1).EffectID(0), Outcome: require(timerFailureSettlement(errors.New("timer interrupted")))})))
	diagnostic, failedStep := failure.Failure()
	if !failedStep || diagnostic.Code() != failureCodeDeadlineInterrupted {
		t.Fatal("timer failure lost its classified cause")
	}
	restored := require(definition.Restore(t.Context(), waiting))
	completed := require(restored.Step(t.Context(), turn(2, run.Completion{Effect: turn(1).EffectID(0), Outcome: settled(timerReached{})})))
	output, ok := completed.Output()
	if !ok || !require(output.Decode[time.Time]()).Equal(deadline) {
		t.Fatal("timer completion changed its absolute deadline")
	}
	done := require(definition.Restore(t.Context(), run.RestorePoint{State: require(restored.Snapshot())}))
	if _, err := done.Step(t.Context(), turn(3)); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatal("completed deadline restarted", err)
	}
}

func TestTimerProtocolRejectionAndCancellationAreDefinite(t *testing.T) {
	dispatcher := deadlineDispatcher{}
	for _, raw := range []string{`null`, `{}`, `{"deadline":"not a date"}`, `{"deadline":"2027-01-02T03:04:05Z","unexpected":true}`} {
		effect := require(run.NewDispatcherEffect(require(run.ParsePayload([]byte(raw))), run.EffectPolicy{Replay: run.ReplayPolicyNever}))
		conformancetest.CheckDispatcherRejection(t, dispatcher, effect)
	}
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		runtime := conformancetest.Runtime(t, run.Config{})
		program := require(Compile[time.Time, time.Time](runtime.Compiler(), Config{Name: "test.cancel_timer", Description: "Cancel an owned timer.", Policy: Deadline{}}))
		handle := require(runtime.Start(t.Context(), program, run.StartRequest[time.Time]{ID: run.StartID{Scope: "timer", Key: "cancel"}, Input: now.Add(time.Hour)}))
		synctest.Wait()
		if err := handle.Cancel(t.Context(), run.Cancellation{Target: handle.ID(), Reason: "cancel before deadline"}); err != nil {
			t.Fatal(err)
		}
		result := require(handle.Await(t.Context()))
		if result.Termination().Status() != run.StatusCanceled || !time.Now().Equal(now) {
			t.Fatal("cancellation waited for the deadline or became uncertain")
		}
	})
}

func TestCompetitionRestorationRejectsContradictoryPendingState(t *testing.T) {
	compiler := conformancetest.Compiler(t)
	candidate := require(Compile[time.Time, time.Time](compiler, Config{Name: "test.candidate", Description: "Wait.", Policy: Deadline{}}))
	program := require(Compile[[]run.ChildSpec, FirstSuccessResult](compiler, Config{Name: "test.competition", Description: "Choose a candidate.", Policy: FirstSuccess{MaxCandidates: 2, Revision: "accept", Accept: func(run.ChildKey, run.Termination) (bool, error) { return true, nil }}}))
	definition := program.Definition()
	a := run.ChildSpec{Key: require(run.ParseChildKey("a")), ProgramRef: candidate.ProgramRef(), Input: require(run.EncodePayload(time.Now()))}
	b := a
	b.Key = require(run.ParseChildKey("b"))
	for _, candidates := range [][]run.ChildSpec{nil, {a, a}, {a, b, a}} {
		if _, err := definition.Start(require(run.EncodePayload(candidates))); !errors.Is(err, run.ErrInvalidPayload) {
			t.Fatalf("invalid competition candidates: %v", err)
		}
	}
	execution := require(definition.Start(require(run.EncodePayload([]run.ChildSpec{a, b}))))
	initial := require(execution.Snapshot())
	conformancetest.CheckRestoreCancellation(t, definition, run.RestorePoint{State: initial})
	missing := require(run.ParsePayload([]byte(`{"calls":[{"key":"a","invocation":null},{"key":"b","invocation":null}]}`)))
	if _, err := definition.Restore(t.Context(), run.RestorePoint{State: require(run.NewExecutionState(firstSuccessStateKind, missing))}); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("competition restored candidates without obligations", err)
	}
	for _, state := range []firstSuccessState{
		{Proposals: []run.ChildSpec{a, a}},
		{Proposals: []run.ChildSpec{a, b}, Calls: []candidateCall{{Key: a.Key, Invocation: child.Pending(turn(1).EffectID(0))}}},
		{Calls: []candidateCall{{Key: a.Key, Invocation: child.Pending(turn(1).EffectID(0))}, {Key: a.Key, Invocation: child.Pending(turn(1).EffectID(1))}}},
		{Proposals: []run.ChildSpec{a, b}, Winner: new(uint32(0))},
		{Calls: []candidateCall{{Key: a.Key, Invocation: child.Exited(ended(1))}}, Winner: new(uint32(0))},
		{Calls: []candidateCall{{Key: b.Key, Invocation: child.Rejected(require(run.NewFailure(run.FailureKindContract, "test.rejected", "start refused")))}}},
	} {
		encoded := require(run.NewExecutionState(firstSuccessStateKind, state))
		if _, err := definition.Restore(t.Context(), run.RestorePoint{State: encoded}); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatalf("contradictory competition state admitted: %+v, %v", state, err)
		}
	}
}

func TestCompetitionReturnsAllRejectionsAndPropagatesPredicateFailure(t *testing.T) {
	compiler := conformancetest.Compiler(t)
	candidate := require(Compile[time.Time, time.Time](compiler, Config{Name: "test.candidate", Description: "Wait.", Policy: Deadline{}}))
	input := require(run.EncodePayload([]run.ChildSpec{{Key: require(run.ParseChildKey("candidate")), ProgramRef: candidate.ProgramRef(), Input: require(run.EncodePayload(time.Now()))}}))
	cause := errors.New("cannot assess candidate")
	for _, sample := range []struct {
		revision string
		failure  error
	}{{"reject", nil}, {"fail", cause}} {
		program := require(Compile[[]run.ChildSpec, FirstSuccessResult](compiler, Config{Name: "test.competition", Description: "Assess one candidate.", Policy: FirstSuccess{MaxCandidates: 1, Revision: sample.revision, Accept: func(run.ChildKey, run.Termination) (bool, error) { return false, sample.failure }}}))
		execution := require(program.Definition().Start(input))
		require(execution.Step(t.Context(), turn(1)))
		process := require(turn(1).Process.Child(require(run.ParseChildKey("candidate"))))
		transition, err := execution.Step(t.Context(), turn(2, run.Completion{Effect: turn(1).EffectID(0), Outcome: settled(process)}, run.Exit{Child: process, Termination: ended("finished")}))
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
		result := require(output.Decode[FirstSuccessResult]())
		if !ok || result.Winner != nil || len(result.Candidates) != 1 {
			t.Fatal("unacceptable result became a winner")
		}
	}
	program := require(Compile[[]run.ChildSpec, FirstSuccessResult](compiler, Config{Name: "test.rejection", Description: "Retain child start rejection.", Policy: FirstSuccess{MaxCandidates: 1, Revision: "accept", Accept: func(run.ChildKey, run.Termination) (bool, error) {
		t.Fatal("rejected child start reached predicate")
		return true, nil
	}}}))
	execution := require(program.Definition().Start(input))
	require(execution.Step(t.Context(), turn(1)))
	failure := require(run.NewFailure(run.FailureKindContract, "test.rejected", "child start rejected"))
	outcome := require(run.NewFailedSettlement(failure, run.Payload{}))
	transition := require(execution.Step(t.Context(), turn(2, run.Completion{Effect: turn(1).EffectID(0), Outcome: outcome})))
	output, ok := transition.Output()
	result := require(output.Decode[FirstSuccessResult]())
	if !ok || result.Winner != nil || result.Candidates[0].Rejection == nil || result.Candidates[0].Rejection.Code() != failure.Code() {
		t.Fatal("child start rejection lost its terminal evidence")
	}
}

func TestFirstSuccessJudgesNewExitsInDeclarationOrder(t *testing.T) {
	var judged []string
	program := require(Compile[[]run.ChildSpec, FirstSuccessResult](conformancetest.Compiler(t), Config{
		Name: "test.selection", Description: "Select one candidate in each window.", Policy: FirstSuccess{
			MaxCandidates: 4, Revision: "except-first", Accept: func(key run.ChildKey, _ run.Termination) (bool, error) {
				judged = append(judged, key.String())
				return key.String() != "a", nil
			},
		},
	}))
	var specs []run.ChildSpec
	var children []run.ProcessID
	for _, name := range []string{"a", "b", "c", "d"} {
		key := require(run.ParseChildKey(name))
		specs = append(specs, run.ChildSpec{Key: key, ProgramRef: program.ProgramRef(), Input: require(run.EncodePayload([]run.ChildSpec{}))})
		children = append(children, require(turn(1).Process.Child(key)))
	}
	definition := program.Definition()
	execution := require(definition.Start(require(run.EncodePayload(specs))))
	require(execution.Step(t.Context(), turn(1)))
	require(execution.Step(t.Context(), turn(2,
		run.Completion{Effect: turn(1).EffectID(0), Outcome: settled(children[0])},
		run.Exit{Child: children[0], Termination: ended("early")},
	)))
	if len(judged) != 0 {
		t.Fatal("selection ran before the remaining starts settled", judged)
	}
	require(execution.Step(t.Context(), turn(3,
		run.Completion{Effect: turn(1).EffectID(1), Outcome: settled(children[1])},
		run.Completion{Effect: turn(1).EffectID(2), Outcome: settled(children[2])},
		run.Completion{Effect: turn(1).EffectID(3), Outcome: settled(children[3])},
	)))
	if !slices.Equal(judged, []string{"a"}) {
		t.Fatal("selection lost an exit delivered before admission", judged)
	}
	execution = require(definition.Restore(t.Context(), run.RestorePoint{State: require(execution.Snapshot())}))
	judged = nil
	cancel := require(execution.Step(t.Context(), turn(4,
		run.Exit{Child: children[2], Termination: ended("arrived first")},
		run.Exit{Child: children[1], Termination: ended("declared first")},
	)))
	if cancel.EffectCount() != 1 || !slices.Equal(judged, []string{"b"}) {
		t.Fatalf("after recovery: judged %v, declared %d cancellations", judged, cancel.EffectCount())
	}
	final := require(execution.Step(t.Context(), turn(5,
		run.Exit{Child: children[3], Termination: ended("late")},
		run.Completion{Effect: turn(4).EffectID(0), Outcome: settled(struct{}{})},
	)))
	payload, complete := final.Output()
	if !complete {
		t.Fatal("the last cancellation and exit did not complete the competition")
	}
	out := require(payload.Decode[FirstSuccessResult]())
	if out.Winner == nil || *out.Winner != 1 || len(out.Candidates) != len(specs) {
		t.Fatal("tie or drain changed the winner", out)
	}
}

func TestCompetitionRestorationBindsEachObligationToItsDeclaredCandidate(t *testing.T) {
	compiler := conformancetest.Compiler(t)
	program := require(Compile[[]run.ChildSpec, FirstSuccessResult](compiler, Config{Name: "test.competition", Description: "Bind candidate obligations.", Policy: FirstSuccess{MaxCandidates: 3, Revision: "accept", Accept: func(run.ChildKey, run.Termination) (bool, error) { return true, nil }}}))
	a := run.ChildSpec{Key: require(run.ParseChildKey("a")), ProgramRef: program.ProgramRef(), Input: require(run.EncodePayload([]run.ChildSpec{}))}
	b := a
	b.Key = require(run.ParseChildKey("b"))
	processA := require(turn(1).Process.Child(a.Key))
	processB := require(turn(1).Process.Child(b.Key))
	foreign := require(turn(1).Process.Child(require(run.ParseChildKey("foreign"))))
	otherParent := require(run.ParseProcessID("other"))
	otherChild := require(otherParent.Child(b.Key))
	otherRequest := turn(1).EffectID(1)
	otherRequest.Process = otherParent
	termination := ended("winner")
	calls := func(left, right child.Invocation) []candidateCall {
		return []candidateCall{{Key: a.Key, Invocation: left}, {Key: b.Key, Invocation: right}}
	}
	cancellations := func(pending ...bool) *cancellationBatch {
		return &cancellationBatch{Process: turn(2).Process, Step: 2, Pending: pending}
	}
	rejection := child.Rejected(require(run.NewFailure(run.FailureKindContract, "test.declined", "no grant")))
	for _, sample := range []struct {
		name  string
		state firstSuccessState
	}{
		{"duplicate child start identity", firstSuccessState{Calls: calls(child.Pending(turn(1).EffectID(0)), child.Pending(turn(1).EffectID(0)))}},
		{"swapped child start identity", firstSuccessState{Calls: calls(child.Pending(turn(1).EffectID(1)), child.Pending(turn(1).EffectID(0)))}},
		{"different child start turn", firstSuccessState{Calls: calls(child.Pending(turn(1).EffectID(0)), child.Pending(turn(2).EffectID(1)))}},
		{"different child start parent", firstSuccessState{Calls: calls(child.Pending(turn(1).EffectID(0)), child.Pending(otherRequest))}},
		{"duplicate child", firstSuccessState{Calls: calls(child.Running(processA), child.Running(processA))}},
		{"undeclared child", firstSuccessState{Calls: calls(child.Running(processA), child.Running(foreign))}},
		{"different child parent", firstSuccessState{Calls: calls(child.Running(processA), child.Running(otherChild))}},
		{"winner before admission", firstSuccessState{Calls: calls(child.Exited(termination), child.Pending(turn(1).EffectID(1))), Winner: new(uint32(0))}},
		{"a rejected start cannot fill a settled gap", firstSuccessState{
			Calls:  append(calls(child.Exited(termination), child.Running(processB)), candidateCall{Key: require(run.ParseChildKey("rejected")), Invocation: rejection}),
			Winner: new(uint32(0)), Cancellations: cancellations(false, true),
		}},
		{"cancel a rejected start", firstSuccessState{Calls: calls(child.Exited(termination), rejection), Winner: new(uint32(0)), Cancellations: cancellations(true)}},
		{"missing cancellation step", firstSuccessState{Calls: calls(child.Exited(termination), child.Running(processB)), Winner: new(uint32(0)), Cancellations: &cancellationBatch{Process: turn(2).Process, Pending: []bool{true}}}},
		{"empty cancellation batch", firstSuccessState{Calls: calls(child.Exited(termination), child.Running(processB)), Winner: new(uint32(0)), Cancellations: cancellations()}},
		{"settled cancellation suffix", firstSuccessState{Calls: calls(child.Exited(termination), child.Running(processB)), Winner: new(uint32(0)), Cancellations: cancellations(false)}},
		{"cancellation without winner", firstSuccessState{Calls: calls(child.Running(processA), child.Running(processB)), Cancellations: cancellations(true)}},
		{"cancellation for different parent", firstSuccessState{Calls: calls(child.Exited(termination), child.Running(processB)), Winner: new(uint32(0)), Cancellations: &cancellationBatch{Process: otherRequest.Process, Step: 2, Pending: []bool{true}}}},
		{"cancellation outside loser range", firstSuccessState{Calls: calls(child.Exited(termination), child.Running(processB)), Winner: new(uint32(0)), Cancellations: cancellations(false, true)}},
		{"too many cancellations", firstSuccessState{Calls: calls(child.Exited(termination), child.Running(processB)), Winner: new(uint32(0)), Cancellations: cancellations(true, true)}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			state := require(run.NewExecutionState(firstSuccessStateKind, sample.state))
			if _, err := program.Definition().Restore(t.Context(), run.RestorePoint{State: state}); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("restored obligations were not bound to candidate declarations: %v", err)
			}
		})
	}
}

func TestFirstSuccessRestoreKeepsAnAcceptedWinnerThroughDrain(t *testing.T) {
	compiler := conformancetest.Compiler(t)
	candidate := require(Compile[time.Time, time.Time](compiler, Config{Name: "test.candidate", Description: "Wait.", Policy: Deadline{}}))
	program := require(Compile[[]run.ChildSpec, FirstSuccessResult](compiler, Config{Name: "test.competition", Description: "Choose a positive result.", Policy: FirstSuccess{
		MaxCandidates: 3, Revision: "positive", Accept: func(_ run.ChildKey, outcome run.Termination) (bool, error) {
			payload, _ := outcome.Output()
			value, err := payload.Decode[int]()
			return value > 0, err
		},
	}}))
	definition := program.Definition()
	a := run.ChildSpec{Key: require(run.ParseChildKey("a")), ProgramRef: candidate.ProgramRef(), Input: require(run.EncodePayload(time.Unix(0, 0).UTC()))}
	b := a
	b.Key = require(run.ParseChildKey("b"))
	c := a
	c.Key = require(run.ParseChildKey("c"))
	processA := require(turn(1).Process.Child(a.Key))
	processB := require(turn(1).Process.Child(b.Key))
	processC := require(turn(1).Process.Child(c.Key))
	execution := require(definition.Start(require(run.EncodePayload([]run.ChildSpec{a, b, c}))))
	require(execution.Step(t.Context(), turn(1)))
	require(execution.Step(t.Context(), turn(2,
		run.Completion{Effect: turn(1).EffectID(0), Outcome: settled(processA)},
		run.Completion{Effect: turn(1).EffectID(1), Outcome: settled(processB)},
		run.Completion{Effect: turn(1).EffectID(2), Outcome: settled(processC)},
		run.Exit{Child: processB, Termination: ended(1)},
	)))
	won := require(execution.Snapshot())
	for _, first := range []uint32{0, 1} {
		t.Run([]string{"first receipt", "last receipt"}[first], func(t *testing.T) {
			partial := require(definition.Restore(t.Context(), run.RestorePoint{State: won}))
			receipt := func(index uint32) run.Completion {
				return run.Completion{Effect: turn(2).EffectID(index), Outcome: settled(struct{}{})}
			}
			transition := require(partial.Step(t.Context(), turn(3, receipt(first), run.Exit{Child: processC, Termination: ended(2)})))
			if transition.Kind() != run.TransitionKindYield || transition.EffectCount() != 0 {
				t.Fatal("late exit reopened selection")
			}
			saved := require(partial.Snapshot())
			other := 1 - first
			stale := receipt(other)
			stale.Effect.Step++
			foreign := receipt(other)
			foreign.Effect.Process = require(run.ParseProcessID("another"))
			failure := receipt(other)
			failure.Outcome = require(run.NewFailedSettlement(require(run.NewFailure(run.FailureKindContract, "test.cancel", "failed")), run.Payload{}))
			for _, msg := range []run.Message{receipt(first), stale, foreign, failure, receipt(2)} {
				restored := require(definition.Restore(t.Context(), run.RestorePoint{State: saved}))
				if _, err := restored.Step(t.Context(), turn(4, msg)); !errors.Is(err, ErrInvalidProtocol) {
					t.Fatalf("invalid receipt %v accepted: %v", msg, err)
				}
			}
			restored := require(definition.Restore(t.Context(), run.RestorePoint{State: saved}))
			waiting := require(restored.Step(t.Context(), turn(4, run.Exit{Child: processA, Termination: ended(3)})))
			if waiting.Kind() != run.TransitionKindYield {
				t.Fatal("exits settled a cancellation receipt")
			}
			restored = require(definition.Restore(t.Context(), run.RestorePoint{State: require(restored.Snapshot())}))
			finished := require(restored.Step(t.Context(), turn(5, receipt(other))))
			payload, ok := finished.Output()
			if !ok {
				t.Fatal("last receipt did not drain the competition")
			}
			result := require(payload.Decode[FirstSuccessResult]())
			if result.Winner == nil || *result.Winner != 1 {
				t.Fatal("recovery changed the winning candidate")
			}
		})
	}

	drain := func(value int) firstSuccessState {
		restored := require(definition.Restore(t.Context(), run.RestorePoint{State: won}))
		waiting := require(restored.Step(t.Context(), turn(3,
			run.Completion{Effect: turn(2).EffectID(0), Outcome: settled(struct{}{})},
			run.Completion{Effect: turn(2).EffectID(1), Outcome: settled(struct{}{})},
			run.Exit{Child: processA, Termination: ended(value)},
		)))
		if waiting.Kind() != run.TransitionKindYield {
			t.Fatal("competition finished before the last exit")
		}
		snapshot := require(restored.Snapshot())
		resumed := require(definition.Restore(t.Context(), run.RestorePoint{State: snapshot}))
		transition := require(resumed.Step(t.Context(), turn(4, run.Exit{Child: processC, Termination: ended(-1)})))
		output, ok := transition.Output()
		if !ok {
			t.Fatal("drained competition did not complete")
		}
		result := require(output.Decode[FirstSuccessResult]())
		if result.Winner == nil || *result.Winner != 1 {
			t.Fatalf("later exit displaced the original winner: %+v", result)
		}
		return require(snapshot.Payload().Decode[firstSuccessState]())
	}
	drain(2)
	state := drain(-1)
	for _, test := range []struct {
		name   string
		mutate func(*firstSuccessState)
	}{
		{"declined winner", func(s *firstSuccessState) { s.Winner = new(uint32(0)) }},
		{"missing winner", func(s *firstSuccessState) { s.Winner = nil }},
		{"undecodable winning result", func(s *firstSuccessState) { s.Calls[1].Invocation = child.Exited(ended("invalid")) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := state
			s.Calls = slices.Clone(s.Calls)
			test.mutate(&s)
			if _, err := definition.Restore(t.Context(), run.RestorePoint{State: require(run.NewExecutionState(firstSuccessStateKind, s))}); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("competition accepted a state inconsistent with its predicate: %v", err)
			}
		})
	}
}
