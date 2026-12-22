package workflow

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
)

var failureChildNotCompleted = run.NewFailureClassification(run.FailureKindExternal, "workflow.child.not_completed")

type execution struct {
	definition *definition
	input      run.Payload
	state      executionState
}

func (e *execution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(executionStateKind, e.state)
}

func (e *execution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	transition, err := e.advance(ctx, turn)
	if err != nil {
		shape := e.stage().shape
		return run.Transition{}, fmt.Errorf("%s %q: %w", shape.Kind, shape.ID, err)
	}
	return transition, nil
}

// advance runs Stages until one waits for a child, so a Step ends only with
// child work to wait for or the outcome of the graph.
func (e *execution) advance(ctx context.Context, turn run.Turn) (run.Transition, error) {
	for _, message := range turn.Messages.All {
		if !e.state.accept(message) {
			return run.Transition{}, ErrInvalidProtocol
		}
	}
	consumed := uint32(turn.Messages.Len())
	if turn.Step == 1 {
		if err := e.enter(0, e.input); err != nil {
			return run.Transition{}, err
		}
	}
	for {
		starts, err := e.refill(ctx, turn.Process)
		if err != nil {
			return run.Transition{}, err
		}
		if e.state.Children.Open() > 0 {
			return run.Yield(consumed, starts)
		}
		outputs, failure := e.outputs()
		if failure.Valid() {
			return run.Fail(consumed, failure)
		}
		result, err := e.state.batch.finish(ctx, outputs)
		if err != nil {
			return run.Transition{}, err
		}
		switch {
		case result.again != nil:
			err = e.visit(*result.again, result.value)
		case uint64(e.state.StageIndex)+1 == uint64(len(e.definition.stages)):
			return run.Complete(consumed, result.value)
		default:
			err = e.enter(e.state.StageIndex+1, result.value)
		}
		if err != nil {
			return run.Transition{}, err
		}
	}
}

func (e *execution) stage() Stage { return e.definition.stages[e.state.StageIndex] }

// enter begins the Stage at index on input.
func (e *execution) enter(index uint32, input run.Payload) error {
	e.state = executionState{StageIndex: index}
	begin := e.stage().begin
	if begin == nil {
		return e.visit(cursor{}, input)
	}
	at, err := begin(input)
	if err != nil {
		return err
	}
	return e.visit(at, input)
}

// visit opens the batch the current Stage runs at one cursor.
func (e *execution) visit(at cursor, input run.Payload) error {
	stage := e.stage()
	opened, err := stage.visit(at, input)
	if err != nil {
		return err
	}
	e.state = executionState{StageIndex: e.state.StageIndex, At: at, batch: opened}
	if stage.retainsInput && e.state.StageIndex > 0 {
		e.state.Input = input
	}
	return nil
}

// refill starts members until the batch runs as many as it may.
func (e *execution) refill(ctx context.Context, parent run.ProcessID) ([]run.Effect, error) {
	var starts []run.Effect
	for e.state.refillable() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		next := e.state.batch.members[e.state.Children.Len()]
		key, err := e.stage().childKey(next)
		if err != nil {
			return nil, err
		}
		spec, err := next.child.Spec(key, next.input)
		if err != nil {
			return nil, err
		}
		start, err := e.state.Children.Start(parent, spec)
		if err != nil {
			return nil, err
		}
		starts = append(starts, start)
	}
	return starts, ctx.Err()
}

// outputs reads a drained batch in member order, so the earliest declared
// failure is the one the Workflow reports.
func (e *execution) outputs() ([]run.Payload, run.Failure) {
	outputs := make([]run.Payload, e.state.Children.Len())
	for position, invocation := range e.state.Children.All() {
		subject := "child of Stage " + e.stage().shape.ID
		if id := e.state.batch.members[position].id; id != "" {
			subject = "child " + id + " of Stage " + e.stage().shape.ID
		}
		output, failure := invocation.Outcome(failureChildNotCompleted, subject)
		if failure.Valid() {
			return nil, failure
		}
		outputs[position] = output
	}
	return outputs, run.Failure{}
}

var _ run.Execution = (*execution)(nil)
