package planning

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/operation"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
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

// childOf binds a Program these tests never run: they deliver its messages.
func childOf[I, O any](t testing.TB) run.ChildBinding {
	t.Helper()
	program := planningValue(operation.Compile(conformancetest.Compiler(t), operation.Config[I, O]{
		Name: "test.planning.child", Description: "Stand in for one child.",
		Perform: func(context.Context, operation.Request[I]) (O, error) { panic("the child ran") },
	}))
	return run.ChildBinding{Program: program.Erase()}
}

func validationConfig(t testing.TB) Config {
	t.Helper()
	done := mustCondition(t, "world.done", TruthTrue)
	action := mustAction(t, ActionConfig{Name: "action.finish", Description: "Finish ready work.",
		Preconditions: []Condition{mustCondition(t, "world.ready", TruthTrue)}, Effects: []Condition{done}})
	return Config{
		Revision: "validation",
		Sensor:   childOf[string, WorldState](t),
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
		Actions: []ActionBinding{{Action: action, Child: childOf[string, string](t)}},
	}
}

func validationTurn(step uint64, messages ...run.Message) run.Turn {
	return run.Turn{Process: planningValue(run.ParseProcessID("planning-validation")), Step: step, Messages: planningValue(run.NewInbox(messages...))}
}

func validationWorld(t testing.TB) WorldState {
	t.Helper()
	return mustWorldState(t, mustCondition(t, "world.ready", TruthTrue))
}

func completedWith(value any) run.Termination { return termination(map[string]any{"output": value}) }

func failedWith(failure run.Failure) run.Termination {
	return termination(map[string]any{"failure": &failure})
}

func termination(facts map[string]any) run.Termination {
	var decoded run.Termination
	if err := jsonv2.Unmarshal(planningValue(jsonv2.Marshal(facts)), &decoded); err != nil {
		panic(err)
	}
	return decoded
}

// ends delivers the start receipt and the exit of the child a Step requested.
func ends(awaiting run.Execution, request run.EffectID, termination run.Termination) []run.Message {
	process := planningValue(request.Process.Child(planningValue(awaiting.(*execution).state.childKey())))
	return []run.Message{
		run.Completion{Effect: request, Outcome: planningValue(run.NewSettlement(run.SettlementStatusSucceeded, planningValue(run.EncodePayload(process))))},
		run.Exit{Child: process, Termination: termination},
	}
}

func rejects(request run.EffectID, failure run.Failure) run.Message {
	return run.Completion{Effect: request, Outcome: planningValue(run.NewFailedSettlement(failure, run.Payload{}))}
}

func TestPlanningRestorePreservesActionAndProgressOwnership(t *testing.T) {
	config := validationConfig(t)
	definition := planningValue(validationDefinition(config))
	input := planningValue(run.EncodePayload("task"))
	name := config.Actions[0].Action.Name()
	acting := func() executionState {
		return executionState{WorldState: validationWorld(t), Action: name, Child: child.Pending()}
	}
	request := validationTurn(2).EffectID(0)
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input, planningValue(new(acting()).snapshot()), request.Process, request.Position())); err != nil {
		t.Fatalf("valid pending action rejected: %v", err)
	}
	for _, awaiting := range []executionState{acting(), {WorldState: validationWorld(t), Sensing: true, Child: child.Pending()}} {
		snapshot := planningValue(awaiting.snapshot())
		if strings.Contains(string(snapshot.Payload().JSON()), `"effect"`) {
			t.Fatal("snapshot retained a kernel identity")
		}
		for _, effects := range [][]run.EffectPosition{nil, {validationTurn(2).EffectID(1).Position()}, {validationTurn(1).EffectID(0).Position(), request.Position()}} {
			if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input, snapshot, request.Process, effects...)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("restored one pending child with effects %v: %v", effects, err)
			}
		}
	}
	attempt := func(status AttemptStatus) Attempt {
		return Attempt{ActionName: run.QualifiedName(name), Status: status}
	}
	reached := func(s *executionState) {
		s.WorldState = planningValue(s.WorldState.Apply(slices.Collect(config.Goal.Conditions())...))
	}
	for _, test := range []struct {
		name   string
		change func(*executionState)
	}{
		{"no action to perform", func(s *executionState) { s.Action = "" }},
		{"unknown action", func(s *executionState) { s.Action = "action.unknown" }},
		{"unknown confirmed action", func(s *executionState) { s.Action, s.Sensing = "action.unknown", true }},
		{"action after reaching the goal", reached},
		{"confirmation of an action started after reaching the goal", func(s *executionState) {
			reached(s)
			s.Sensing = true
		}},
		{"inapplicable action", func(s *executionState) { s.WorldState = WorldState{} }},
		{"excluded current action", func(s *executionState) {
			s.Attempts = []Attempt{{ActionName: run.QualifiedName(name), Status: AttemptFailed, Diagnostic: "refused"}}
		}},
		{"attempt unknown action", func(s *executionState) {
			s.Attempts = []Attempt{{ActionName: "action.unknown", Status: AttemptSucceeded}}
		}},
		{"attempt missing diagnostic", func(s *executionState) { s.Attempts = []Attempt{attempt(AttemptFailed)} }},
		{"attempt after exclusion", func(s *executionState) {
			s.Attempts = []Attempt{attempt(AttemptUnconfirmed), attempt(AttemptSucceeded)}
		}},
		{"attempt bound includes pending", func(s *executionState) {
			s.Attempts = []Attempt{attempt(AttemptSucceeded), attempt(AttemptSucceeded), attempt(AttemptSucceeded)}
		}},
		{"rejected child", func(s *executionState) {
			s.Child = child.Rejected(planningValue(run.NewFailure(run.FailureKindExternal, "test.admission.rejected", "child refused")))
		}},
		{"finished child", func(s *executionState) { s.Child = child.Exited(completedWith("done")) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := acting()
			test.change(&state)
			if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input, planningValue(state.snapshot()), request.Process, request.Position())); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("restored contradictory progress: %v", err)
			}
		})
	}
}

func TestPlanningChildRestoreRequiresTheExactOutstandingAttempt(t *testing.T) {
	definition := planningValue(validationDefinition(validationConfig(t)))
	input := planningValue(run.EncodePayload("task"))
	acting := executionState{WorldState: validationWorld(t), Action: "action.finish"}
	for _, sensing := range []bool{false, true} {
		state := acting
		state.Sensing = sensing
		request := validationTurn(2).EffectID(0)
		process := planningValue(request.Process.Child(planningValue(state.childKey())))
		state.Child = child.Running(process)
		running := planningValue(state.snapshot())
		restored, err := definition.Restore(t.Context(), runtest.RestorePoint(input, running, request.Process))
		if err != nil {
			t.Fatalf("valid child ownership rejected: %v", err)
		}
		if owned := restored.(*execution).state.Child.Process(); owned != process {
			t.Fatalf("restored child %v, want %v", owned, process)
		}
		if _, err = definition.Restore(t.Context(), runtest.RestorePoint(input, running, request.Process, request.Position())); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatal("running child retained its start Effect", err)
		}
		state.Child = child.Pending()
		pending := runtest.RestorePoint(input, planningValue(state.snapshot()), request.Process, request.Position())
		other := state
		other.Attempts = []Attempt{{ActionName: "action.finish", Status: AttemptSucceeded}}
		for _, key := range []run.ChildKey{planningValue(other.childKey()), planningValue(run.ParseChildKey("planning.unrelated"))} {
			current := planningValue(definition.Restore(t.Context(), pending))
			receipt := run.Completion{Effect: request, Outcome: planningValue(run.NewSettlement(run.SettlementStatusSucceeded, planningValue(run.EncodePayload(planningValue(request.Process.Child(key))))))}
			if _, err := current.Step(t.Context(), validationTurn(3, receipt)); !errors.Is(err, child.ErrInvalidMessage) {
				t.Fatal("accepted unrelated child", err)
			}
		}
	}
}

func TestPlanningRestoresQueuedMessagesAndKeepsFailedActionsExcluded(t *testing.T) {
	d := planningValue(validationDefinition(validationConfig(t)))
	input := planningValue(run.EncodePayload("work"))
	current := planningValue(d.Start(input))
	next := planningValue(current.Step(t.Context(), validationTurn(1)))
	refused := failedWith(planningValue(run.NewFailure(run.FailureKindExternal, "test.refused", "refused")))
	started := make(map[run.ChildKey]bool)
	for index, outcome := range []run.Termination{completedWith(validationWorld(t)), refused, completedWith(validationWorld(t))} {
		if next.EffectCount() != 1 {
			t.Fatalf("step %d declared %d effects", index+1, next.EffectCount())
		}
		start, ok := next.Effects()[0].ChildStart()
		if !ok || started[start.Key] {
			t.Fatalf("step %d reused a child: %+v", index+1, start)
		}
		started[start.Key] = true
		request := validationTurn(uint64(index + 1)).EffectID(0)
		turn := validationTurn(request.Step+1, ends(current, request, outcome)...)
		checkpoint := run.ProcessCheckpoint{Started: run.Started{Process: turn.Process, Input: input}, State: planningValue(current.Snapshot()), Inbox: turn.Messages}
		current = planningValue(d.Restore(t.Context(), checkpoint.RestorePoint()))
		next = planningValue(current.Step(t.Context(), turn))
	}
	payload, done := next.Output()
	if !done {
		t.Fatal("the failed action was offered to the planner again")
	}
	result := planningValue(payload.Decode[Output]())
	if result.Outcome != OutcomeStuck || len(result.Attempts) != 1 || result.Attempts[0].Status != AttemptFailed || result.Attempts[0].Diagnostic != "test.refused: refused" {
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
			state := executionState{Sensing: true, Child: child.Pending()}
			observed := validationWorld(t)
			if test.confirm {
				state.Action = config.Actions[0].Action.Name()
				state.WorldState = observed
				observed = planningValue(observed.Apply(slices.Collect(config.Goal.Conditions())...))
			}
			execution := planningValue(definition.Restore(t.Context(), runtest.RestorePoint(planningValue(run.EncodePayload("work")), planningValue(state.snapshot()), request.Process, request.Position())))
			next := planningValue(execution.Step(t.Context(), validationTurn(4, ends(execution, request, completedWith(observed))...)))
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

// observed starts an Execution and delivers its first observation.
func observed(t *testing.T, config Config) (run.Execution, run.Transition, error) {
	t.Helper()
	execution := planningValue(planningValue(validationDefinition(config)).Start(planningValue(run.EncodePayload("task"))))
	planningValue(execution.Step(t.Context(), validationTurn(1)))
	transition, err := execution.Step(t.Context(), validationTurn(2, ends(execution, validationTurn(1).EffectID(0), completedWith(validationWorld(t)))...))
	return execution, transition, err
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
		{"planner failure", func(context.Context, Problem) (Plan, bool, error) { return Plan{}, false, cause }, failureCodePlannerFailed, run.FailureKindExecution, nil},
		{"empty plan for unmet goal", func(context.Context, Problem) (Plan, bool, error) { return planningValue(NewPlan()), true, nil }, failureCodePlannerContract, run.FailureKindContract, nil},
		{"action outside domain", func(context.Context, Problem) (Plan, bool, error) {
			return planningValue(NewPlan("action.unbound")), true, nil
		}, failureCodePlannerContract, run.FailureKindContract, nil},
		{"canceled search", func(context.Context, Problem) (Plan, bool, error) { return Plan{}, false, context.Canceled }, "", run.FailureKindInvalid, context.Canceled},
		{"expired search", func(context.Context, Problem) (Plan, bool, error) { return Plan{}, false, context.DeadlineExceeded }, "", run.FailureKindInvalid, context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := validationConfig(t)
			config.Planner = test.planner
			_, transition, err := observed(t, config)
			if test.wantErr != nil {
				if !errors.Is(err, test.wantErr) || transition.Valid() {
					t.Fatalf("search cancellation became a durable semantic failure: %+v, %v", transition, err)
				}
				return
			}
			failure, failed := transition.Failure()
			if err != nil || !failed || failure.Code() != test.code || failure.Kind() != test.kind || transition.Consumed() != 2 {
				t.Fatalf("planner failure classification: %+v, %v", transition, err)
			}
		})
	}
}

func TestPlanningEndsWhenSensingDoesNotComplete(t *testing.T) {
	failure := planningValue(run.NewFailure(run.FailureKindExternal, "test.sensor.unavailable", "observation unavailable"))
	request := validationTurn(1).EffectID(0)
	for _, test := range []struct {
		name     string
		messages func(run.Execution) []run.Message
		code     string
		consumed uint32
	}{
		{"failed sensor", func(e run.Execution) []run.Message { return ends(e, request, failedWith(failure)) }, failure.Code(), 2},
		{"rejected sensor", func(run.Execution) []run.Message { return []run.Message{rejects(request, failure)} }, failure.Code(), 1},
		{"canceled sensor", func(e run.Execution) []run.Message {
			return ends(e, request, termination(map[string]any{"cause": run.TerminationCauseHostCancellation, "reason": "stop sensing"}))
		}, failureCodeSensorNotCompleted, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			execution := planningValue(planningValue(validationDefinition(validationConfig(t))).Start(planningValue(run.EncodePayload("task"))))
			planningValue(execution.Step(t.Context(), validationTurn(1)))
			transition := planningValue(execution.Step(t.Context(), validationTurn(2, test.messages(execution)...)))
			got, failed := transition.Failure()
			if !failed || got.Code() != test.code || got.Kind() != run.FailureKindExternal || transition.EffectCount() != 0 || transition.Consumed() != test.consumed {
				t.Fatalf("sensing failure was retried or misclassified: %+v", transition)
			}
		})
	}
}

func TestPlanningChildInputFailureDeclaresNoChildStart(t *testing.T) {
	for _, test := range []struct {
		name  string
		input ChildInputFunc
		code  string
	}{
		{"conversion error", func(run.Payload, WorldState) (run.Payload, error) {
			return run.Payload{}, errors.New("conversion refused")
		}, failureCodeChildInputFailed},
		{"invalid output", func(run.Payload, WorldState) (run.Payload, error) { return run.Payload{}, nil }, failureCodeChildInputInvalid},
		{"schema violation", func(run.Payload, WorldState) (run.Payload, error) { return run.EncodePayload(42) }, failureCodeChildInputInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := validationConfig(t)
			config.Actions[0].Input = test.input
			_, transition, err := observed(t, config)
			failure, failed := transition.Failure()
			if err != nil || !failed || failure.Code() != test.code || failure.Kind() != run.FailureKindContract || transition.EffectCount() != 0 {
				t.Fatalf("invalid child input declared a child start: %+v, %v", transition, err)
			}
		})
	}
}

func TestPlanningChildRejectionIsObservedBeforeReplanning(t *testing.T) {
	config := validationConfig(t)
	execution, start, err := observed(t, config)
	if err != nil {
		t.Fatal(err)
	}
	if spec, ok := start.Effects()[0].ChildStart(); !ok || spec.ProgramRef != config.Actions[0].Child.Program.ProgramRef() {
		t.Fatal("planning did not start the action's child")
	}
	failure := planningValue(run.NewFailure(run.FailureKindContract, "test.child.rejected", "admission refused"))
	observe := planningValue(execution.Step(t.Context(), validationTurn(3, rejects(validationTurn(2).EffectID(0), failure))))
	if spec, ok := observe.Effects()[0].ChildStart(); !ok || spec.ProgramRef != config.Sensor.Program.ProgramRef() {
		t.Fatal("child rejection replanned against an old world observation")
	}
	complete := planningValue(execution.Step(t.Context(), validationTurn(4, ends(execution, validationTurn(3).EffectID(0), completedWith(validationWorld(t)))...)))
	payload, completed := complete.Output()
	if !completed {
		t.Fatal("excluded child action was selected again")
	}
	output := planningValue(payload.Decode[Output]())
	if output.Outcome != OutcomeStuck || len(output.Attempts) != 1 || output.Attempts[0].Status != AttemptFailed || output.Attempts[0].Diagnostic != failure.Code()+": "+failure.Message() {
		t.Fatalf("rejection lost its attempt fact: %+v", output)
	}
}

func TestPlanningDefinitionRejectsIncompleteOrMismatchedDeclarations(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*Config)
	}{
		{"finite zero attempts", func(c *Config) { c.MaxActionAttempts = run.NewQuota(0) }},
		{"missing planner", func(c *Config) { c.Planner = PlannerFunc(nil) }},
		{"missing goal", func(c *Config) { c.Goal = Goal{} }},
		{"missing sensor", func(c *Config) { c.Sensor = run.ChildBinding{} }},
		{"sensor of another input", func(c *Config) { c.Sensor = childOf[int, WorldState](t) }},
		{"sensor of another output", func(c *Config) { c.Sensor = childOf[string, string](t) }},
		{"invalid action", func(c *Config) { c.Actions[0].Action = Action{} }},
		{"missing child", func(c *Config) { c.Actions[0].Child = run.ChildBinding{} }},
		{"child of another input", func(c *Config) { c.Actions[0].Child = childOf[int, int](t) }},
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
	config := validationConfig(t)
	config.Revision = ""
	if _, err := validationDefinition(config); !errors.Is(err, run.ErrInvalidProgram) {
		t.Fatalf("opaque callbacks without a revision: %v", err)
	}
	if _, err := Compile[chan int](conformancetest.Compiler(t), validationConfig(t)); err == nil {
		t.Fatal("compilation accepted an input with no portable schema")
	}
}

func TestPlanningIdentityCoversEveryChildGrant(t *testing.T) {
	compiler := conformancetest.Compiler(t)
	config := validationConfig(t)
	before := planningValue(Compile[string](compiler, config)).ProgramRef()
	grant := run.Budget{Steps: run.NewQuota(7)}
	for name, change := range map[string]func(*Config){
		"sensor budget": func(c *Config) { c.Sensor.Budget = grant },
		"action budget": func(c *Config) { c.Actions[0].Child.Budget = grant },
	} {
		changed := validationConfig(t)
		change(&changed)
		if planningValue(Compile[string](compiler, changed)).ProgramRef() == before {
			t.Errorf("%s was omitted from the program identity", name)
		}
	}
}

func TestStrategyDoesNotRetainProcessAuthority(t *testing.T) {
	for _, value := range []reflect.Type{reflect.TypeFor[definition](), reflect.TypeFor[execution]()} {
		t.Run(value.Name(), func(t *testing.T) { conformancetest.AssertNoProcessAuthority(t, value) })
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
