package workflow

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
)

const reasonBranchLost = "another branch completed first"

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

func (e *execution) advance(ctx context.Context, turn run.Turn) (run.Transition, error) {
	decided := e.state.Winner != nil
	for _, message := range turn.Inbox.Messages() {
		if !e.state.accept(message) {
			return run.Transition{}, ErrInvalidProtocol
		}
	}
	if turn.Step == 1 {
		if err := e.enter(0, e.input); err != nil {
			return run.Transition{}, err
		}
	}
	for {
		effects, err := e.refill(ctx, turn.Process)
		if err == nil && !decided && e.state.Winner != nil {
			effects, err = e.cancelLosers()
		}
		if err != nil {
			return run.Transition{}, err
		}
		if e.state.Children.Open() > 0 {
			return run.Yield(effects)
		}
		results, failure := e.results()
		if failure.Valid() {
			return run.Fail(failure)
		}
		next, err := e.state.batch.finish(ctx, results)
		if err != nil {
			return run.Transition{}, err
		}
		switch {
		case next.repeatAt != nil:
			err = e.visit(*next.repeatAt, next.value)
		case uint64(e.state.StageIndex)+1 == uint64(len(e.definition.stages)):
			return run.Complete(next.value)
		default:
			err = e.enter(e.state.StageIndex+1, next.value)
		}
		if err != nil {
			return run.Transition{}, err
		}
	}
}

func (e *execution) stage() Stage { return e.definition.stages[e.state.StageIndex] }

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

func (e *execution) cancelLosers() ([]run.Effect, error) {
	var effects []run.Effect
	for _, invocation := range e.state.Children.All() {
		if invocation.Done() {
			continue
		}
		effect, err := run.NewChildCancelEffect(invocation.Process(), reasonBranchLost)
		if err != nil {
			return nil, err
		}
		effects = append(effects, effect)
	}
	return effects, nil
}

func (e *execution) results() ([]AttemptResult[run.Payload], run.Failure) {
	if winner := e.state.Winner; winner != nil {
		return []AttemptResult[run.Payload]{e.state.result(int(*winner))}, run.Failure{}
	}
	results := make([]AttemptResult[run.Payload], e.state.Children.Len())
	for position, invocation := range e.state.Children.All() {
		results[position] = e.state.result(position)
		if e.state.batch.need == needAnswer {
			continue
		}
		subject := "child of Stage " + e.stage().shape.ID
		if id := e.state.batch.members[position].id; id != "" {
			subject = "child " + id + " of Stage " + e.stage().shape.ID
		}
		if _, failure := invocation.Outcome(failureChildNotCompleted, subject); failure.Valid() {
			return nil, failure
		}
	}
	return results, run.Failure{}
}

var _ run.Execution = (*execution)(nil)
