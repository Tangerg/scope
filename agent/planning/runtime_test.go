package planning_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/operation"
	"github.com/Tangerg/scope/agent/planning"
	"github.com/Tangerg/scope/agent/planning/goap"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/invocation"
)

func require[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

type observedWorld struct {
	mu           sync.Mutex
	state        planning.WorldState
	observations int
}

func (o *observedWorld) sensor(compiler *run.Compiler) run.ChildBinding {
	program := require(operation.Compile(compiler, operation.Config[string, planning.WorldState]{
		Name: "test.sensor", Description: "Observe the world.", Safety: operation.ReadOnly,
		Perform: func(context.Context, operation.Request[string]) (planning.WorldState, error) {
			o.mu.Lock()
			defer o.mu.Unlock()
			o.observations++
			return o.state, nil
		},
	}))
	return run.ChildBinding{Program: program.Erase()}
}

func (o *observedWorld) apply(effect planning.Condition) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.state = require(o.state.Apply(effect))
}

func performing[I any](compiler *run.Compiler, name string, perform func(operation.Request[I]) error) run.ChildBinding {
	program := require(operation.Compile(compiler, operation.Config[I, struct{}]{
		Name: name, Description: "Perform one action.",
		Perform: func(_ context.Context, request operation.Request[I]) (struct{}, error) {
			return struct{}{}, perform(request)
		},
	}))
	return run.ChildBinding{Program: program.Erase()}
}

func domain() (planning.Condition, planning.Goal, planning.Action) {
	done := require(planning.NewCondition("world.done", planning.TruthTrue))
	goal := require(planning.NewGoal(planning.GoalConfig{Name: "goal.done", Description: "Finish the observed work.", Conditions: []planning.Condition{done}}))
	action := require(planning.NewAction(planning.ActionConfig{Name: "finish", Description: "Attempt to finish the work.", Effects: []planning.Condition{done}}))
	return done, goal, action
}

func baseConfig(goal planning.Goal, sensor run.ChildBinding, actions ...planning.ActionBinding) planning.Config {
	return planning.Config{Name: "test.planning", Description: "Plan against observed truth.", Revision: "test-planning", Goal: goal, Actions: actions, Planner: goap.New(goap.Config{}), Sensor: sensor, MaxActionAttempts: run.NewQuota(3)}
}

func TestPlanningConfirmsEffectsThroughSensor(t *testing.T) {
	for _, observed := range []bool{true, false} {
		t.Run(map[bool]string{true: "observed", false: "unconfirmed"}[observed], func(t *testing.T) {
			runtime := conformancetest.Runtime(t, run.Config{})
			done, goal, action := domain()
			world := &observedWorld{}
			config := baseConfig(goal, world.sensor(runtime.Compiler()), planning.ActionBinding{Action: action, Child: performing(runtime.Compiler(), "test.finish", func(operation.Request[string]) error {
				if observed {
					world.apply(done)
				}
				return nil
			})})
			output := require(runtime.Run(t.Context(), require(planning.Compile[string](runtime.Compiler(), config)), "work"))
			expectedOutcome, expectedAttempt := planning.OutcomeStuck, planning.AttemptUnconfirmed
			if observed {
				expectedOutcome, expectedAttempt = planning.OutcomeAchieved, planning.AttemptSucceeded
			}
			if output.Outcome != expectedOutcome || len(output.Attempts) != 1 || output.Attempts[0].Status != expectedAttempt || world.observations != 2 {
				t.Fatalf("output=%+v observations=%d", output, world.observations)
			}
		})
	}
}

func TestPlanningAlreadySatisfiedAndBoundedAttempts(t *testing.T) {
	for _, already := range []bool{true, false} {
		t.Run(map[bool]string{true: "already satisfied", false: "finite bound"}[already], func(t *testing.T) {
			runtime := conformancetest.Runtime(t, run.Config{})
			done, goal, action := domain()
			world := &observedWorld{}
			if already {
				world.apply(done)
			}
			config := baseConfig(goal, world.sensor(runtime.Compiler()), planning.ActionBinding{Action: action, Child: performing(runtime.Compiler(), "test.finish", func(operation.Request[string]) error {
				return &invocation.Failure{Kind: invocation.FailureFailed, Cause: errors.New("definite refusal")}
			})})
			config.MaxActionAttempts = run.NewQuota(1)

			output := require(runtime.Run(t.Context(), require(planning.Compile[string](runtime.Compiler(), config)), "work"))
			if already {
				if output.Outcome != planning.OutcomeAchieved || len(output.Attempts) != 0 {
					t.Fatal(output)
				}
			} else if output.Outcome != planning.OutcomeExhausted || len(output.Attempts) != 1 || output.Attempts[0].Status != planning.AttemptFailed {
				t.Fatal(output)
			}
		})
	}
}

// An Action whose child cannot tell whether it ran holds the plan until a Host
// resolves that child, even across recovery, and is never performed again.
func TestPlanningWaitsForAnUncertainActionAcrossRecovery(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	done, goal, action := domain()
	world := &observedWorld{}
	var calls atomic.Int32
	compile := func(compiler *run.Compiler) run.Program[string, planning.Output] {
		return require(planning.Compile[string](compiler, baseConfig(goal, world.sensor(compiler), planning.ActionBinding{Action: action, Child: performing(compiler, "test.finish", func(operation.Request[string]) error {
			calls.Add(1)
			world.apply(done)
			return errors.New("acknowledgment lost")
		})})))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	handle := require(runtime.Start(ctx, compile(runtime.Compiler()), run.StartRequest[string]{ID: run.StartID{Scope: "test", Key: t.Name()}, Input: "work"}))
	var unknown run.EffectID
	for entry, err := range runtime.Observe(ctx, handle.ID(), 0) {
		if err != nil {
			t.Fatal(err)
		}
		if settled, ok := entry.Record.(run.EffectSettled); ok && settled.Outcome.Status() == run.SettlementStatusUnknown {
			unknown = settled.ID
			break
		}
	}
	if parent, _ := unknown.Process.Parent(); parent != handle.ID() {
		t.Fatalf("the uncertain call belongs to %v, want the action's child", unknown.Process)
	}
	if err := runtime.Close(ctx); err != nil {
		t.Fatal(err)
	}
	replacement := conformancetest.Runtime(t, run.Config{Store: store})
	recovered := require(replacement.Recover(ctx, compile(replacement.Compiler()), handle.ID()))
	if err := recovered.ReplayUnknownEffect(ctx, unknown); !errors.Is(err, run.ErrEffectReplayForbidden) {
		t.Fatalf("uncertain action can replay: %v", err)
	}
	performed := require(run.NewSettlement(run.SettlementStatusSucceeded, require(run.EncodePayload(struct{}{}))))
	if err := recovered.ResolveUnknownEffect(ctx, unknown, performed); err != nil {
		t.Fatal(err)
	}
	output := require(require(recovered.Await(ctx)).Output())
	if output.Outcome != planning.OutcomeAchieved || calls.Load() != 1 {
		t.Fatalf("output=%+v calls=%d", output, calls.Load())
	}
}

func TestPlanningReapsEveryChildItStarts(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	done, goal, action := domain()
	world := &observedWorld{}
	config := baseConfig(goal, world.sensor(runtime.Compiler()), planning.ActionBinding{Action: action, Child: performing(runtime.Compiler(), "test.finish", func(operation.Request[string]) error {
		world.apply(done)
		return nil
	})})
	handle := require(runtime.Start(t.Context(), require(planning.Compile[string](runtime.Compiler(), config)), run.StartRequest[string]{ID: run.StartID{Scope: "test", Key: t.Name()}, Input: "work"}))
	if output := require(require(handle.Await(t.Context())).Output()); output.Outcome != planning.OutcomeAchieved || len(output.Attempts) != 1 {
		t.Fatal(output)
	}
	log := require(runtime.History(t.Context(), handle.ID()))
	started := 0
	for _, entry := range log.Entries {
		if _, ok := entry.Record.(run.Spawned); ok {
			started++
		}
	}
	if started != 3 || len(require(log.Inspect()).Processes) != 1 {
		t.Fatalf("started %d children, want two observations and one action, all reaped", started)
	}
}

func TestPlanningCancellationDrainsItsSensor(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	runtime := conformancetest.Runtime(t, run.Config{})
	_, goal, _ := domain()
	entered := make(chan struct{})
	sensor := require(operation.Compile(runtime.Compiler(), operation.Config[string, planning.WorldState]{
		Name: "test.sensor", Description: "Observe the world.", Safety: operation.ReadOnly,
		Perform: func(ctx context.Context, _ operation.Request[string]) (planning.WorldState, error) {
			close(entered)
			<-ctx.Done()
			return planning.WorldState{}, ctx.Err()
		},
	}))
	program := require(planning.Compile[string](runtime.Compiler(), baseConfig(goal, run.ChildBinding{Program: sensor.Erase()})))
	handle := require(runtime.Start(ctx, program, run.StartRequest[string]{ID: run.StartID{Scope: "test", Key: t.Name()}, Input: "observe"}))
	<-entered
	if err := handle.Cancel(ctx, run.Cancellation{Target: handle.ID(), Reason: "cancel the planning process"}); err != nil {
		t.Fatal(err)
	}
	if status := require(handle.Await(ctx)).Termination().Status(); status != run.StatusCanceled {
		t.Fatalf("cancellation became unresolved or failed: %s", status)
	}
}
