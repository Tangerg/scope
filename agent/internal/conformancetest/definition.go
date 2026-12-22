// Package conformancetest holds the fixtures and checks that every Strategy's
// tests share: captured Turns, scripted dispatchers, restoration and cancellation
// probes, and the guard that keeps Process authority out of a Strategy.
package conformancetest

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

const Build run.Build = "strategy-conformance"

func Runtime(t testing.TB, config run.Config) *run.Runtime {
	t.Helper()
	if config.Store == nil {
		config.Store = run.NewMemoryStore()
	}
	if config.Build == "" {
		config.Build = Build
	}
	runtime, err := run.New(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Close(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	return runtime
}

func Run(t *testing.T, binding run.BindingConfig, config run.Config, input run.Payload) run.Result[run.Payload] {
	t.Helper()
	runtime := Runtime(t, config)
	original := binding.Definition
	recorder := &recordingDefinition{definition: original}
	binding.Definition = recorder
	program, err := runtime.Build().Bind[run.Payload, run.Payload](binding)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := runtime.Start(t.Context(), program, run.StartRequest[run.Payload]{ID: run.StartID{Scope: "conformance", Key: rand.Text()}, Input: input})
	if err != nil {
		t.Fatal(err)
	}
	result, err := handle.Await(t.Context())
	if err != nil || result.Termination().Status() != run.StatusCompleted {
		t.Fatalf("result %s: %v", result.Termination().Status(), err)
	}
	first, cases := recorder.recorded()
	for _, sample := range cases {
		CheckRestoreCancellation(t, original, sample.Point)
	}
	runtest.RunDefinitionConformance(t, runtest.DefinitionConformanceConfig{Definition: original, Input: input, InitialTurn: first, RestoredCases: cases})
	return result
}

type recordingDefinition struct {
	definition run.Definition
	mu         sync.Mutex
	first      run.Turn
	cases      []runtest.ExecutionConformanceCase
}

func (r *recordingDefinition) Descriptor() run.Descriptor { return r.definition.Descriptor() }

func (r *recordingDefinition) Start(input run.Payload) (run.Execution, error) {
	execution, err := r.definition.Start(input)
	if err != nil {
		return nil, err
	}
	return &recordingExecution{input: input, execution: execution, recorder: r}, nil
}

func (r *recordingDefinition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	execution, err := r.definition.Restore(ctx, point)
	if err != nil {
		return nil, err
	}
	recorded := &recordingExecution{input: point.Input, execution: execution, recorder: r}
	for id := range point.Effects {
		recorded.effects = append(recorded.effects, id.Position())
	}
	return recorded, nil
}

func (r *recordingDefinition) record(point run.RestorePoint, turn run.Turn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if turn.Step == 1 {
		r.first = turn
		return
	}
	r.cases = append(r.cases, runtest.ExecutionConformanceCase{Name: fmt.Sprintf("step_%d", turn.Step), Point: point, Turn: turn})
}

func (r *recordingDefinition) recorded() (run.Turn, []runtest.ExecutionConformanceCase) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.first, slices.Clone(r.cases)
}

type recordingExecution struct {
	input     run.Payload
	effects   []run.EffectPosition
	execution run.Execution
	recorder  *recordingDefinition
}

func (r *recordingExecution) Snapshot() (run.ExecutionState, error) { return r.execution.Snapshot() }

func (r *recordingExecution) Operand(effect run.EffectID) any {
	source, ok := r.execution.(run.OperandSource)
	if !ok {
		return nil
	}
	return source.Operand(effect)
}

func (r *recordingExecution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	var state run.ExecutionState
	if turn.Step > 1 {
		var err error
		if state, err = r.execution.Snapshot(); err != nil {
			return run.Transition{}, err
		}
	}
	transition, err := r.execution.Step(ctx, turn)
	if err != nil {
		return run.Transition{}, err
	}
	point := runtest.RestorePoint(r.input, state, turn.Process, r.effects...)
	r.recorder.record(point, turn)
	r.effects = runtest.UnconsumedEffects(point, turn, transition)
	return transition, nil
}
