package planning

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
	"github.com/Tangerg/scope/agent/workflow"
	"github.com/Tangerg/scope/jsonschema"
)

func planningValue[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func validationDefinition(config Config) (*definition, error) {
	binding, err := config.binding(planningValue(jsonschema.For[string]()))
	if err != nil {
		return nil, err
	}
	return binding.Definition.(*definition), nil
}

func validationConfig(t testing.TB) Config {
	t.Helper()
	done := mustCondition(t, "world.done", TruthTrue)
	action := mustAction(t, ActionConfig{Name: "action.finish", Description: "Finish ready work.",
		Preconditions: []Condition{mustCondition(t, "world.ready", TruthTrue)}, Effects: []Condition{done}})
	return Config{
		Revision: "validation",
		Sensor:   SensorFunc(func(context.Context, SenseRequest) (WorldState, error) { return validationWorld(t), nil }),
		Name:     "test.planning.validation", Description: "Validate planning ownership and recovery.",
		Goal:              mustGoal(t, done),
		MaxActionAttempts: run.NewQuota(3),
		Planner: PlannerFunc(func(_ context.Context, problem Problem) (Plan, bool, error) {
			for candidate := range problem.Actions() {
				plan, err := NewPlan(candidate.Name())
				return plan, true, err
			}
			return Plan{}, false, nil
		}),
		Actions: []ActionBinding{planningValue(NewDispatcherBinding(DispatcherBindingConfig{
			Action: action,
			Executor: ActionExecutorFunc(func(context.Context, ActionRequest) (ActionResult, error) {
				return ActionSucceeded(), nil
			}),
		}))},
	}
}

func validationTurn(step uint64, messages ...run.Message) run.Turn {
	return run.Turn{Process: planningValue(run.ParseProcessID("planning-validation")), Step: step, Messages: planningValue(run.NewInbox(messages...))}
}

func validationWorld(t testing.TB) WorldState {
	t.Helper()
	return mustWorldState(t, mustCondition(t, "world.ready", TruthTrue))
}

func TestPlanningRestoreDistinguishesNullInputFromAbsent(t *testing.T) {
	config := validationConfig(t)
	nullable := planningValue(jsonschema.Parse([]byte(`{"type":["string","null"]}`)))
	current := planningValue(config.binding(nullable)).Definition
	input := planningValue(run.ParsePayload([]byte("null")))
	if _, err := current.Descriptor().AdmitInput(input); err != nil {
		t.Fatal(err)
	}
	initial := planningValue(current.Start(input))
	checkpoint := planningValue(initial.Snapshot())
	if _, err := current.Restore(t.Context(), run.RestorePoint{State: checkpoint}); err != nil {
		t.Fatalf("lost explicit null: %v", err)
	}
	stringsOnly := planningValue(validationDefinition(config))
	if _, err := stringsOnly.Restore(t.Context(), run.RestorePoint{State: checkpoint}); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatalf("non-nullable input accepted null: %v", err)
	}
	absent := planningValue(run.ParsePayload([]byte(`{"world_state":{"conditions":[]}}`)))
	if _, err := current.Restore(t.Context(), run.RestorePoint{State: planningValue(run.NewExecutionState(executionStateKind, absent))}); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatalf("accepted missing input: %v", err)
	}
}

func TestActionRequiresAnExplicitObservation(t *testing.T) {
	for _, raw := range []string{
		`{"input":"ok","action":{"name":"finish"}}`,
		`{"input":"ok","action":{"name":"finish","world_state":null}}`,
	} {
		if _, err := decodeEffect(planningValue(run.ParsePayload([]byte(raw)))); !errors.Is(err, ErrInvalidProtocol) {
			t.Errorf("accepted missing observation in %s: %v", raw, err)
		}
	}
	empty := planningValue(run.ParsePayload([]byte(`{"input":"ok","action":{"name":"finish","world_state":{"conditions":[]}}}`)))
	if _, err := decodeEffect(empty); err != nil {
		t.Fatalf("rejected empty observation: %v", err)
	}
}

func TestPlanningRestorePreservesActionAndProgressOwnership(t *testing.T) {
	config := validationConfig(t)
	definition := planningValue(validationDefinition(config))
	newState := func() executionState {
		return executionState{Input: planningValue(run.EncodePayload("task")), WorldState: validationWorld(t),
			Action: &awaitedAction{Name: config.Actions[0].Action().Name()}}
	}
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(planningValue(newState().snapshot()), validationTurn(1).Process, validationTurn(2).EffectID(0).Position())); err != nil {
		t.Fatalf("valid pending action rejected: %v", err)
	}
	initial := executionState{Input: planningValue(run.EncodePayload("task")), WorldState: validationWorld(t)}
	observation := initial
	observation.Sense = &awaitedSense{}
	for _, pending := range []executionState{newState(), observation} {
		snapshot := planningValue(pending.snapshot())
		if strings.Contains(string(snapshot.Payload().JSON()), `"effect"`) {
			t.Fatal("snapshot retained a kernel identity")
		}
		for _, effects := range [][]run.EffectPosition{nil, {validationTurn(2).EffectID(1).Position()}, {validationTurn(1).EffectID(0).Position(), validationTurn(2).EffectID(0).Position()}} {
			if _, err := definition.Restore(t.Context(), runtest.RestorePoint(snapshot, validationTurn(1).Process, effects...)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("restored one pending operation with effects %v: %v", effects, err)
			}
		}
	}
	encoded := string(planningValue(initial.snapshot()).Payload().JSON())
	withoutEffect := planningValue(run.ParsePayload([]byte(strings.TrimSuffix(encoded, "}") + `,"sense":{}}`)))
	if _, err := definition.Restore(t.Context(), run.RestorePoint{State: planningValue(run.NewExecutionState(executionStateKind, withoutEffect))}); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatalf("observation without its Effect restored: %v", err)
	}
	for _, test := range []struct {
		name   string
		change func(*executionState)
	}{
		{"observation beside action", func(s *executionState) {
			s.Sense = &awaitedSense{}
		}},
		{"input schema", func(s *executionState) { s.Input = planningValue(run.EncodePayload(42)) }},
		{"unknown action", func(s *executionState) { s.Action.Name = "action.unknown" }},
		{"unknown confirmed action", func(s *executionState) {
			s.Action, s.Sense = nil, &awaitedSense{Confirms: "action.unknown"}
		}},
		{"action after reaching the goal", func(s *executionState) {
			s.WorldState = planningValue(s.WorldState.Apply(slices.Collect(config.Goal.Conditions())...))
		}},
		{"confirmation of an action started after reaching the goal", func(s *executionState) {
			s.WorldState = planningValue(s.WorldState.Apply(slices.Collect(config.Goal.Conditions())...))
			s.Action, s.Sense = nil, &awaitedSense{Confirms: s.Action.Name}
		}},
		{"inapplicable action", func(s *executionState) { s.WorldState = WorldState{} }},
		{"excluded current action", func(s *executionState) {
			s.Attempts = []Attempt{{ActionName: run.QualifiedName(s.Action.Name), Status: AttemptFailed, Diagnostic: "refused"}}
		}},
		{"attempt unknown action", func(s *executionState) {
			s.Attempts = []Attempt{{ActionName: "action.unknown", Status: AttemptSucceeded}}
		}},
		{"attempt missing diagnostic", func(s *executionState) {
			s.Attempts = []Attempt{{ActionName: run.QualifiedName(s.Action.Name), Status: AttemptFailed}}
		}},
		{"attempt after exclusion", func(s *executionState) {
			s.Attempts = []Attempt{{ActionName: run.QualifiedName(s.Action.Name), Status: AttemptUnconfirmed}, {ActionName: run.QualifiedName(s.Action.Name), Status: AttemptSucceeded}}
		}},
		{"attempt bound includes pending", func(s *executionState) {
			s.Attempts = []Attempt{{ActionName: run.QualifiedName(s.Action.Name), Status: AttemptSucceeded}, {ActionName: run.QualifiedName(s.Action.Name), Status: AttemptSucceeded}, {ActionName: run.QualifiedName(s.Action.Name), Status: AttemptSucceeded}}
		}},
		{"dispatcher retains child", func(s *executionState) {
			s.Action.Child = new(child.Running(planningValue(validationTurn(1).Process.Child(planningValue(planningChildKey(s.Action.Name, 1))))))
		}},
		{"initial observation repeats attempts", func(s *executionState) {
			s.Attempts = []Attempt{{ActionName: run.QualifiedName(s.Action.Name), Status: AttemptSucceeded}}
			s.Action = nil
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := newState()
			test.change(&state)
			if _, err := definition.Restore(t.Context(), runtest.RestorePoint(planningValue(state.snapshot()), validationTurn(1).Process, validationTurn(2).EffectID(0).Position())); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("restored contradictory progress: %v", err)
			}
		})
	}
}

func TestPlanningChildRestoreRequiresTheExactOutstandingAttempt(t *testing.T) {
	config := validationConfig(t)
	runtime := conformancetest.Runtime(t, run.Config{})
	stage := planningValue(workflow.Transform("identity", func(value string) (string, error) { return value, nil }))
	program := planningValue(workflow.Compile[string, string](runtime.Compiler(), workflow.Config{Name: "test.planning.child", Description: "Perform one planning action.", Revision: "one", Stages: []workflow.Stage{stage}}))
	config.Actions[0] = planningValue(NewChildBinding(ChildBindingConfig{Action: config.Actions[0].Action(), Child: run.ChildBinding{Program: program.Erase()}}))
	definition := planningValue(validationDefinition(config))
	key := planningValue(planningChildKey(config.Actions[0].Action().Name(), 1))
	newState := func() executionState {
		return executionState{Input: planningValue(run.EncodePayload("task")), WorldState: validationWorld(t),
			Action: &awaitedAction{Name: config.Actions[0].Action().Name(), Child: new(child.Running(planningValue(validationTurn(1).Process.Child(key))))}}
	}
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(planningValue(newState().snapshot()), validationTurn(1).Process)); err != nil {
		t.Fatalf("valid child ownership rejected: %v", err)
	}
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(planningValue(newState().snapshot()), validationTurn(1).Process, validationTurn(2).EffectID(0).Position())); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("running child retained its start Effect", err)
	}
	pending := newState()
	request := validationTurn(2).EffectID(0)
	pending.Action.Child = new(child.Pending())
	snapshot := planningValue(pending.snapshot())
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(snapshot, request.Process, validationTurn(2).EffectID(1).Position())); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("accepted wrong request ordinal", err)
	}
	for _, other := range []run.ChildKey{planningValue(planningChildKey("action.other", 1)), planningValue(planningChildKey(pending.Action.Name, 2))} {
		current := planningValue(definition.Restore(t.Context(), runtest.RestorePoint(snapshot, request.Process, request.Position())))
		payload := planningValue(run.EncodePayload(planningValue(request.Process.Child(other))))
		receipt := run.Completion{Effect: request, Outcome: planningValue(run.NewSettlement(run.SettlementStatusSucceeded, payload))}
		if _, err := current.Step(t.Context(), validationTurn(3, receipt)); !errors.Is(err, child.ErrInvalidMessage) {
			t.Fatal("accepted unrelated child", err)
		}
	}
	failed := planningValue(run.NewFailure(run.FailureKindExternal, "test.admission.rejected", "child refused"))
	for _, test := range []struct {
		name   string
		change func(*executionState)
	}{
		{"missing child", func(s *executionState) { s.Action.Child = nil }},
		{"already rejected", func(s *executionState) { s.Action.Child = new(child.Rejected(failed)) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := newState()
			test.change(&state)
			if _, err := definition.Restore(t.Context(), runtest.RestorePoint(planningValue(state.snapshot()), validationTurn(1).Process)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("restored child ownership outside its declared action: %v", err)
			}
		})
	}
}

func TestPlanningRestoresQueuedReceiptsAndKeepsFailedActionsExcluded(t *testing.T) {
	d := planningValue(validationDefinition(validationConfig(t)))
	current := planningValue(d.Start(planningValue(run.EncodePayload("work"))))
	initial := planningValue(current.Snapshot())
	next := planningValue(current.Step(t.Context(), validationTurn(1)))
	observation := planningValue(senseSettlement(validationWorld(t), nil))
	failure := planningValue(NewActionSettlement(planningValue(ActionFailed("refused"))))
	for index, outcome := range []run.Settlement{observation, failure, observation} {
		if next.EffectCount() != 1 {
			t.Fatalf("step %d declared %d effects", index+1, next.EffectCount())
		}
		request := validationTurn(uint64(index + 1)).EffectID(0)
		turn := validationTurn(request.Step+1, run.Completion{Effect: request, Outcome: outcome})
		checkpoint := run.ProcessCheckpoint{Started: run.Started{Process: turn.Process}, State: planningValue(current.Snapshot()), Inbox: turn.Messages}
		point := checkpoint.RestorePoint()
		current = planningValue(d.Restore(t.Context(), point))
		if index == 0 {
			point.State = initial
			if _, err := d.Restore(t.Context(), point); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("initial planning state claimed a queued receipt: %v", err)
			}
		}
		next = planningValue(current.Step(t.Context(), turn))
	}
	payload, done := next.Output()
	if !done {
		t.Fatal("the failed action was offered to the planner again")
	}
	result := planningValue(payload.Decode[Output]())
	if result.Outcome != OutcomeStuck || len(result.Attempts) != 1 || result.Attempts[0].Status != AttemptFailed {
		t.Fatalf("restored attempt history: %+v", result)
	}
}

func TestPlanningCompletionUsesTheObservationThatEndedSearch(t *testing.T) {
	for _, test := range []struct {
		name     string
		confirm  bool
		want     Outcome
		searches int
	}{
		{"no plan on the first observation", false, OutcomeUnreachable, 1},
		{"last allowed attempt reached the goal", true, OutcomeAchieved, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			searches := 0
			config := validationConfig(t)
			config.MaxActionAttempts = run.NewQuota(1)
			config.Planner = PlannerFunc(func(context.Context, Problem) (Plan, bool, error) {
				searches++
				return Plan{}, false, nil
			})
			definition := planningValue(validationDefinition(config))
			request := validationTurn(3).EffectID(0)
			state := executionState{Input: planningValue(run.EncodePayload("work")), Sense: &awaitedSense{}}
			observed := validationWorld(t)
			if test.confirm {
				state.Sense.Confirms = config.Actions[0].Action().Name()
				state.WorldState = observed
				observed = planningValue(observed.Apply(slices.Collect(config.Goal.Conditions())...))
			}
			execution := planningValue(definition.Restore(t.Context(), runtest.RestorePoint(planningValue(state.snapshot()), validationTurn(1).Process, request.Position())))
			completion := run.Completion{Effect: request, Outcome: planningValue(senseSettlement(observed, nil))}
			next := planningValue(execution.Step(t.Context(), validationTurn(4, completion)))
			payload, completed := next.Output()
			if !completed {
				t.Fatalf("observation left a pending transition: %v", next.Kind())
			}
			result := planningValue(payload.Decode[Output]())
			if err := result.Validate(); err != nil || result.Outcome != test.want || searches != test.searches {
				t.Fatalf("outcome %v, planner calls %d: %v", result.Outcome, searches, err)
			}
		})
	}
}

func TestPlanningClassifiesPlannerFailureAndCancellation(t *testing.T) {
	cause := errors.New("search exhausted its memory bound")
	for _, test := range []struct {
		name    string
		planner PlannerFunc
		code    string
		kind    run.FailureKind
		wantErr error
	}{
		{"planner failure", func(context.Context, Problem) (Plan, bool, error) { return Plan{}, false, cause }, failureCodePlanningPlannerFailed, run.FailureKindExecution, nil},
		{"empty plan for unmet goal", func(context.Context, Problem) (Plan, bool, error) { return planningValue(NewPlan()), true, nil }, failureCodePlanningPlannerContract, run.FailureKindContract, nil},
		{"action outside domain", func(context.Context, Problem) (Plan, bool, error) {
			return planningValue(NewPlan("action.unbound")), true, nil
		}, failureCodePlanningPlannerContract, run.FailureKindContract, nil},
		{"canceled search", func(context.Context, Problem) (Plan, bool, error) { return Plan{}, false, context.Canceled }, "", run.FailureKindInvalid, context.Canceled},
		{"expired search", func(context.Context, Problem) (Plan, bool, error) { return Plan{}, false, context.DeadlineExceeded }, "", run.FailureKindInvalid, context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := validationConfig(t)
			config.Planner = test.planner
			definition := planningValue(validationDefinition(config))
			execution := planningValue(definition.Start(planningValue(run.EncodePayload("task"))))
			planningValue(execution.Step(t.Context(), validationTurn(1)))
			completion := run.Completion{Effect: validationTurn(1).EffectID(0), Outcome: planningValue(senseSettlement(validationWorld(t), nil))}
			transition, err := execution.Step(t.Context(), validationTurn(2, completion))
			if test.wantErr != nil {
				if !errors.Is(err, test.wantErr) || transition.Valid() {
					t.Fatalf("search cancellation became a durable semantic failure: %+v, %v", transition, err)
				}
				return
			}
			failure, failed := transition.Failure()
			if err != nil || !failed || failure.Code() != test.code || failure.Kind() != test.kind || transition.Consumed() != 1 {
				t.Fatalf("planner failure classification: %+v, %v", transition, err)
			}
		})
	}
}

func TestPlanningSensingFailuresRemainDefiniteAndClassified(t *testing.T) {
	for _, test := range []struct {
		name    string
		outcome run.Settlement
		code    string
		kind    run.FailureKind
	}{
		{"sensor error", planningValue(senseSettlement(WorldState{}, errors.New("observation unavailable"))), failureCodePlanningSensingFailed, run.FailureKindExternal},
		{"host rejection", planningValue(planningFailureSettlement(ErrInvalidProtocol)), failureCodePlanningDispatchRejected, run.FailureKindContract},
	} {
		t.Run(test.name, func(t *testing.T) {
			definition := planningValue(validationDefinition(validationConfig(t)))
			execution := planningValue(definition.Start(planningValue(run.EncodePayload("task"))))
			planningValue(execution.Step(t.Context(), validationTurn(1)))
			transition := planningValue(execution.Step(t.Context(), validationTurn(2, run.Completion{Effect: validationTurn(1).EffectID(0), Outcome: test.outcome})))
			failure, failed := transition.Failure()
			if !failed || failure.Code() != test.code || failure.Kind() != test.kind || transition.EffectCount() != 0 {
				t.Fatalf("sensing failure was retried or misclassified: %+v", transition)
			}
		})
	}
}

func TestPlanningDispatcherRejectsLocalContractErrorsBeforeExternalWork(t *testing.T) {
	config := validationConfig(t)
	executor := ActionExecutorFunc(func(context.Context, ActionRequest) (ActionResult, error) {
		t.Error("invalid request reached executor")
		return ActionSucceeded(), nil
	})
	config.Actions[0] = planningValue(NewDispatcherBinding(DispatcherBindingConfig{Action: config.Actions[0].Action(), Executor: executor}))
	config.Sensor = SensorFunc(func(context.Context, SenseRequest) (WorldState, error) {
		t.Error("invalid request reached sensor")
		return WorldState{}, nil
	})
	dispatcher := planningValue(config.binding(planningValue(jsonschema.For[string]()))).Dispatcher
	for _, test := range []struct {
		name    string
		payload []byte
	}{
		{"unknown member", []byte(`{"input":"task","other":true}`)},
		{"input schema", mustJSON(t, effectEnvelope{Input: planningValue(run.EncodePayload(42))})},
		{"unknown action", mustJSON(t, effectEnvelope{Input: planningValue(run.EncodePayload("task")), Action: &actionCall{Name: "action.unknown", WorldState: validationWorld(t)}})},
		{"inapplicable action", mustJSON(t, effectEnvelope{Input: planningValue(run.EncodePayload("task")), Action: &actionCall{Name: config.Actions[0].Action().Name()}})},
	} {
		t.Run(test.name, func(t *testing.T) {
			conformancetest.CheckDispatcherRejection(t, dispatcher, planningValue(run.NewDispatcherEffect(planningValue(run.ParsePayload(test.payload)), run.EffectPolicy{Replay: run.ReplayPolicyNever})))
		})
	}
}

func TestPlanningChildInputFailureDeclaresNoChildStart(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	stage := planningValue(workflow.Transform("identity", func(value string) (string, error) { return value, nil }))
	program := planningValue(workflow.Compile[string, string](runtime.Compiler(), workflow.Config{Name: "test.planning.child-input", Description: "Perform one planning action.", Revision: "one", Stages: []workflow.Stage{stage}}))
	for _, test := range []struct {
		name  string
		input ChildInputFunc
		code  string
	}{
		{"conversion error", func(run.Payload, WorldState) (run.Payload, error) {
			return run.Payload{}, errors.New("conversion refused")
		}, failureCodePlanningChildInputFailed},
		{"invalid output", func(run.Payload, WorldState) (run.Payload, error) { return run.Payload{}, nil }, failureCodePlanningChildInputInvalid},
		{"schema violation", func(run.Payload, WorldState) (run.Payload, error) { return run.EncodePayload(42) }, failureCodePlanningChildInputInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := validationConfig(t)
			config.Actions[0] = planningValue(NewChildBinding(ChildBindingConfig{Action: config.Actions[0].Action(), Child: run.ChildBinding{Program: program.Erase()}, Input: test.input}))
			definition := planningValue(validationDefinition(config))
			execution := planningValue(definition.Start(planningValue(run.EncodePayload("task"))))
			planningValue(execution.Step(t.Context(), validationTurn(1)))
			transition := planningValue(execution.Step(t.Context(), validationTurn(2, run.Completion{Effect: validationTurn(1).EffectID(0), Outcome: planningValue(senseSettlement(validationWorld(t), nil))})))
			failure, failed := transition.Failure()
			if !failed || failure.Code() != test.code || failure.Kind() != run.FailureKindContract || transition.EffectCount() != 0 {
				t.Fatalf("invalid child input declared a child start: %+v", transition)
			}
		})
	}
}

// Without an input function the planning input reaches the child unchanged,
// so the two schemas must agree before any Program is built.
func TestPlanningRejectsChildWhoseSchemaCannotAcceptThePlanningInput(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	stage := planningValue(workflow.Transform("count", func(value int) (int, error) { return value, nil }))
	program := planningValue(workflow.Compile[int, int](runtime.Compiler(), workflow.Config{Name: "test.planning.int-child", Description: "Accept a number.", Revision: "one", Stages: []workflow.Stage{stage}}))
	config := validationConfig(t)
	config.Actions[0] = planningValue(NewChildBinding(ChildBindingConfig{Action: config.Actions[0].Action(), Child: run.ChildBinding{Program: program.Erase()}}))
	if _, err := validationDefinition(config); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("newDefinition error = %v, want ErrInvalidConfig", err)
	}
}

func TestPlanningChildRejectionIsObservedBeforeReplanning(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	stage := planningValue(workflow.Transform("identity", func(value string) (string, error) { return value, nil }))
	program := planningValue(workflow.Compile[string, string](runtime.Compiler(), workflow.Config{Name: "test.planning.rejected-child", Description: "Perform one planning action.", Revision: "one", Stages: []workflow.Stage{stage}}))
	config := validationConfig(t)
	config.Actions[0] = planningValue(NewChildBinding(ChildBindingConfig{Action: config.Actions[0].Action(), Child: run.ChildBinding{Program: program.Erase()}}))
	definition := planningValue(validationDefinition(config))
	execution := planningValue(definition.Start(planningValue(run.EncodePayload("task"))))
	planningValue(execution.Step(t.Context(), validationTurn(1)))
	childStart := planningValue(execution.Step(t.Context(), validationTurn(2, run.Completion{Effect: validationTurn(1).EffectID(0), Outcome: planningValue(senseSettlement(validationWorld(t), nil))})))
	if _, ok := childStart.Effects()[0].ChildStart(); !ok {
		t.Fatal("planning did not start a child")
	}
	failure := planningValue(run.NewFailure(run.FailureKindContract, "test.child.rejected", "admission refused"))
	rejected := run.Completion{Effect: validationTurn(2).EffectID(0), Outcome: planningValue(run.NewFailedSettlement(failure, run.Payload{}))}
	observe := planningValue(execution.Step(t.Context(), validationTurn(3, rejected)))
	envelope := planningValue(decodeEffect(observe.Effects()[0].Payload()))
	if envelope.operation() != operationSense {
		t.Fatal("child rejection replanned against an old world observation")
	}
	restored := planningValue(definition.Restore(t.Context(), runtest.RestorePoint(planningValue(execution.Snapshot()), validationTurn(1).Process, validationTurn(3).EffectID(0).Position())))
	complete := planningValue(restored.Step(t.Context(), validationTurn(4, run.Completion{Effect: validationTurn(3).EffectID(0), Outcome: planningValue(senseSettlement(validationWorld(t), nil))})))
	payload, completed := complete.Output()
	if !completed {
		t.Fatal("excluded child action was selected again")
	}
	output := planningValue(payload.Decode[Output]())
	if output.Outcome != OutcomeStuck || len(output.Attempts) != 1 || output.Attempts[0].Status != AttemptFailed || output.Attempts[0].Diagnostic != failure.Code()+": "+failure.Message() {
		t.Fatalf("rejection lost its attempt fact: %+v", output)
	}
}

func TestPlanningDefinitionRejectsUnboundOrAmbiguousActions(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*Config)
	}{
		{"finite zero attempts", func(c *Config) { c.MaxActionAttempts = run.NewQuota(0) }},
		{"missing planner", func(c *Config) { c.Planner = PlannerFunc(nil) }},
		{"invalid action", func(c *Config) { c.Actions = []ActionBinding{{}} }},
		{"duplicate action", func(c *Config) { c.Actions = append(c.Actions, c.Actions[0]) }},
		{"invalid name", func(c *Config) { c.Name = "invalid name" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := validationConfig(t)
			test.change(&config)
			if _, err := validationDefinition(config); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("invalid planning declaration accepted: %v", err)
			}
		})
	}
}

func TestPlanningDomainDeclarationsRejectInvalidAndRepeatedFacts(t *testing.T) {
	done := mustCondition(t, "world.done", TruthTrue)
	for _, test := range []struct {
		name   string
		change func(*ActionConfig)
	}{
		{"name", func(c *ActionConfig) { c.Name = "invalid name" }},
		{"description", func(c *ActionConfig) { c.Description = " untrimmed " }},
		{"invalid precondition", func(c *ActionConfig) { c.Preconditions = []Condition{{}} }},
		{"invalid effect", func(c *ActionConfig) { c.Effects = []Condition{{}} }},
		{"duplicate requirement", func(c *ActionConfig) { c.Preconditions = []Condition{done, done} }},
		{"duplicate prediction", func(c *ActionConfig) { c.Effects = []Condition{done, done} }},
		{"missing prediction", func(c *ActionConfig) { c.Effects = nil }},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := ActionConfig{Name: "action.finish", Description: "Finish one action.", Effects: []Condition{done}}
			test.change(&config)
			if action, err := NewAction(config); action.Valid() || !errors.Is(err, ErrInvalidAction) {
				t.Fatalf("invalid predictive action accepted: %+v %v", action, err)
			}
		})
	}
	for _, config := range []GoalConfig{
		{Name: "invalid name", Description: "Reach the goal.", Conditions: []Condition{done}},
		{Name: "goal.done", Description: "", Conditions: []Condition{done}},
		{Name: "goal.done", Description: "Reach the goal.", Conditions: []Condition{{}}},
		{Name: "goal.done", Description: "Reach the goal.", Conditions: []Condition{done, done}},
	} {
		if goal, err := NewGoal(config); goal.Valid() || !errors.Is(err, ErrInvalidGoal) {
			t.Fatalf("invalid goal accepted: %+v %v", goal, err)
		}
	}
	goal := mustGoal(t, done)
	action := mustAction(t, ActionConfig{Name: "action.finish", Description: "Finish one action.", Effects: []Condition{done}})
	for _, test := range []struct {
		goal    Goal
		actions []Action
	}{
		{Goal{}, []Action{action}}, {goal, []Action{{}}}, {goal, []Action{action, action}},
	} {
		if problem, err := NewProblem(WorldState{}, test.goal, test.actions...); problem.Valid() || !errors.Is(err, ErrInvalidProblem) {
			t.Fatalf("invalid search domain accepted: %+v %v", problem, err)
		}
	}
	if _, err := (Action{}).Cost(WorldState{}); !errors.Is(err, ErrInvalidActionCost) {
		t.Fatalf("invalid action supplied a search cost: %v", err)
	}

	if _, err := NewWorldState(done, done); !errors.Is(err, ErrInvalidWorldState) {
		t.Fatalf("duplicate observations created two fact owners: %v", err)
	}
}

func TestPlanningDecodersPreserveThePreviousValueOnInvalidFacts(t *testing.T) {
	condition := mustCondition(t, "world.ready", TruthTrue)
	if _, err := jsonv2.Marshal(Condition{}); !errors.Is(err, ErrInvalidCondition) {
		t.Fatalf("invalid condition serialized: %v", err)
	}
	if err := jsonv2.Unmarshal([]byte(`{"key":"","truth":"true"}`), &condition); !errors.Is(err, ErrInvalidCondition) || condition.Key() != "world.ready" {
		t.Fatalf("invalid identity partially overwrote a condition: %+v %v", condition, err)
	}
	world := validationWorld(t)
	before := world.Key()
	duplicate := []byte(`{"conditions":[{"key":"world.done","truth":"true"},{"key":"world.done","truth":"false"}]}`)
	if err := jsonv2.Unmarshal(duplicate, &world); !errors.Is(err, ErrInvalidWorldState) || world.Key() != before {
		t.Fatalf("contradictory observation overwrote the complete state: %s %v", world.Key(), err)
	}
}

func TestPlanningBindingsRequireOneExecutionOwner(t *testing.T) {
	config := validationConfig(t)
	action := config.Actions[0].Action()
	executor := ActionExecutorFunc(func(context.Context, ActionRequest) (ActionResult, error) { return ActionSucceeded(), nil })
	for _, invalid := range []DispatcherBindingConfig{
		{}, {Action: action}, {Action: action, Executor: ActionExecutorFunc(nil)},
		{Action: action, Executor: executor, Replay: run.ReplayPolicy("invalid")},
	} {
		if _, err := NewDispatcherBinding(invalid); !errors.Is(err, ErrInvalidAction) {
			t.Fatalf("invalid dispatcher binding was admitted: %v", err)
		}
	}
	if _, err := NewChildBinding(ChildBindingConfig{Action: action}); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("missing child program was bound: %v", err)
	}
	config.Sensor = nil
	if _, err := validationDefinition(config); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("missing sensor was admitted: %v", err)
	}
	for _, replay := range []run.ReplayPolicy{run.ReplayPolicyNever, run.ReplayPolicySameIdentity} {
		binding := planningValue(NewDispatcherBinding(DispatcherBindingConfig{Action: action, Executor: executor, Replay: replay}))
		effect := planningValue(newActionEffect(planningValue(run.EncodePayload("task")), binding.declaration, validationWorld(t)))
		if effect.Policy().Replay != replay {
			t.Fatal("the action Effect did not carry the action's replay declaration")
		}
	}
	sense := planningValue(newSenseEffect(planningValue(run.EncodePayload("task"))))
	if sense.Policy().Replay != run.ReplayPolicySameIdentity {
		t.Fatal("side-effect-free sensing was declared unrepeatable")
	}
}

func TestPlanningCompileRejectsMissingExecutionAuthorityAndInvalidDomain(t *testing.T) {
	config := validationConfig(t)
	binding := planningValue(NewDispatcherBinding(DispatcherBindingConfig{Action: config.Actions[0].Action(), Executor: ActionExecutorFunc(func(context.Context, ActionRequest) (ActionResult, error) { return ActionSucceeded(), nil })}))
	base := Config{Name: config.Name, Description: config.Description, Goal: config.Goal, Actions: []ActionBinding{binding}, Planner: config.Planner, Revision: "one"}
	compiler := conformancetest.Compiler(t)
	if _, err := Compile[string](compiler, base); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("compilation obscured missing execution authority: %v", err)
	}
	base.Goal = Goal{}
	if _, err := Compile[string](compiler, base); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("compilation obscured invalid domain: %v", err)
	}
	base.Goal = config.Goal
	base.Sensor = SensorFunc(func(context.Context, SenseRequest) (WorldState, error) { return validationWorld(t), nil })
	if _, err := Compile[chan int](compiler, base); err == nil {
		t.Fatal("compilation accepted an input with no portable schema")
	}
}

func TestPlanningInvalidExecutorResultRemainsUnknown(t *testing.T) {
	config := validationConfig(t)
	binding := planningValue(NewDispatcherBinding(DispatcherBindingConfig{Action: config.Actions[0].Action(), Executor: ActionExecutorFunc(func(context.Context, ActionRequest) (ActionResult, error) {
		return ActionResult{}, nil
	})}))
	runtime := conformancetest.Runtime(t, run.Config{})
	program := planningValue(Compile[string](runtime.Compiler(), Config{
		Name: config.Name, Description: config.Description, Goal: config.Goal, Actions: []ActionBinding{binding}, Planner: config.Planner, Revision: "one",
		Sensor: SensorFunc(func(context.Context, SenseRequest) (WorldState, error) { return validationWorld(t), nil }),
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	handle := planningValue(runtime.Start(ctx, program, run.StartRequest[string]{ID: run.StartID{Scope: "planning-validation", Key: "invalid-action-result"}, Input: "task"}))
	var unknown run.EffectID
	for entry, err := range handle.Observe(ctx, 0) {
		if err != nil {
			t.Fatal(err)
		}
		if settled, ok := entry.Record.(run.EffectSettled); ok && settled.Outcome.Status() == run.SettlementStatusUnknown {
			unknown = settled.ID
			break
		}
	}
	if !unknown.Valid() {
		t.Fatal("invalid external result became a definite action outcome")
	}
	if err := handle.ReplayUnknownEffect(ctx, unknown); !errors.Is(err, run.ErrEffectReplayForbidden) {
		t.Fatalf("invalid action outcome was implicitly replayable: %v", err)
	}
	if err := handle.Cancel(ctx, run.Cancellation{Target: handle.ID(), Reason: "stop with the action outcome unknown"}); err != nil {
		t.Fatal(err)
	}
	if result := planningValue(handle.Await(ctx)); result.Termination().Status() != run.StatusCanceled {
		t.Fatalf("unknown action outcome replaced the terminal intent: %s", result.Termination().Status())
	}
	process, found := planningValue(handle.Inspect(ctx)).Process(handle.ID())
	if !found || len(process.PendingEffects) != 1 || process.PendingEffects[0].Request.ID() != unknown || process.PendingEffects[0].Outcome.Status() != run.SettlementStatusUnknown {
		t.Fatalf("canceled plan lost its unknown action outcome: %+v", process)
	}
}

func TestPlanningFailureDiagnosticsRequireAnExplicitDefiniteResult(t *testing.T) {
	for _, diagnostic := range []string{"", " untrimmed ", string([]byte{0xff}), strings.Repeat("x", run.MaxDiagnosticBytes+1)} {
		if result, err := ActionFailed(diagnostic); !errors.Is(err, ErrInvalidResult) || result.Valid() {
			t.Fatalf("invalid diagnostic manufactured a definite result: %+v %v", result, err)
		}
	}
	if _, err := NewActionSettlement(ActionResult{}); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("unspecified result manufactured a settlement: %v", err)
	}
}
