package workflow

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/internal/strategy/stepfail"
	"github.com/Tangerg/scope/agent/run"
)

const (
	singleBindingIdentityKind = "single"
)

type execution struct {
	definition *definition
	input      run.Payload
	state      executionState
}

func (e *execution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	switch {
	case e.state.Child != nil:
		return e.advanceChild(ctx, turn)
	case e.state.Fanout != nil:
		return e.advanceFanout(ctx, turn)
	default:
		if turn.Messages.Len() != 0 {
			return run.Transition{}, fmt.Errorf("%w: Stage %q does not accept unsolicited Signals", ErrInvalidProtocol, e.stage().id)
		}
		return e.startStage(ctx, turn, 0, e.input)
	}
}

func (e *execution) Snapshot() (run.ExecutionState, error) {
	return e.state.snapshot()
}

func (e *execution) startStage(ctx context.Context, turn run.Turn, consumedMessages uint32, input run.Payload) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	stage := e.stage()
	switch stage.kind {
	case StageKindTransform:
		value, err := stage.transform(input)
		if err != nil {
			return run.Transition{}, err
		}
		return e.finishStage(ctx, turn, consumedMessages, value)
	case StageKindCall:
		return e.startSingleChild(turn, consumedMessages, input, stage.children[0].binding, "", 0)
	case StageKindSwitch:
		selected, err := stage.selectCase(input)
		if err != nil {
			return run.Transition{}, err
		}
		binding, found := stage.caseBinding(selected)
		if !found {
			return stepfail.Transition(
				consumedMessages, run.FailureKindContract, stage.failureCode(failureSuffixCaseUnknown),
				"Switch Stage "+stage.id+" selected an undeclared case",
			)
		}
		return e.startSingleChild(turn, consumedMessages, input, binding, selected, 0)
	case StageKindFork, StageKindMap:
		return e.startFanout(ctx, turn, consumedMessages, input)
	case StageKindLoop:
		return e.startSingleChild(turn, consumedMessages, input, stage.children[0].binding, "", 1)
	default:
		return run.Transition{}, fmt.Errorf("%w: Stage %q has an unknown kind %q", ErrInvalidExecutionState, stage.id, stage.kind)
	}
}

// startSingleChild runs the child a Call, the selected Switch case, or one
// Loop iteration names.
func (e *execution) startSingleChild(turn run.Turn, consumedMessages uint32, input run.Payload, binding run.ChildBinding, caseID string, iteration uint64) (run.Transition, error) {
	key, err := singleChildKey(e.stage(), caseID, iteration)
	if err != nil {
		return run.Transition{}, err
	}
	spec, err := binding.Spec(key, input)
	if err != nil {
		return run.Transition{}, err
	}
	invocation, effect, err := child.Start(turn.EffectID(0), spec)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.Child = &singleChild{Case: caseID, Iteration: iteration, Invocation: invocation}
	return run.Yield(consumedMessages, []run.Effect{effect})
}

func (e *execution) stageInvocationLabel() string {
	stage := e.stage()
	switch stage.kind {
	case StageKindSwitch:
		return stage.id + ".case." + e.state.Child.Case
	case StageKindLoop:
		return stage.id + ".iteration." + strconv.FormatUint(e.state.Child.Iteration, 10)
	default:
		return stage.id
	}
}

func (e *execution) advanceChild(ctx context.Context, turn run.Turn) (run.Transition, error) {
	invocation := &e.state.Child.Invocation
	consumed, err := invocation.Advance(turn.Messages, ErrInvalidProtocol)
	if err != nil {
		return run.Transition{}, err
	}
	if !invocation.Done() {
		return run.Yield(consumed, nil)
	}
	output, failure, err := invocation.Outcome(e.stage().failureCode(failureSuffixNotCompleted), "child Process for Stage "+e.stageInvocationLabel())
	if err != nil {
		return run.Transition{}, err
	}
	if failure != nil {
		return run.Fail(consumed, *failure)
	}
	if e.stage().kind == StageKindLoop {
		return e.finishLoopIteration(ctx, turn, consumed, output)
	}
	return e.finishStage(ctx, turn, consumed, output)
}

// finishStage starts the next Stage in the same Step, so a Step ends only with
// child work to wait for or the outcome of the graph.
func (e *execution) finishStage(ctx context.Context, turn run.Turn, consumedMessages uint32, output run.Payload) (run.Transition, error) {
	if uint64(e.state.StageIndex)+1 == uint64(len(e.definition.stages)) {
		return run.Complete(consumedMessages, output)
	}
	e.state = executionState{StageIndex: e.state.StageIndex + 1}
	return e.startStage(ctx, turn, consumedMessages, output)
}

func (e *execution) stage() Stage {
	return e.definition.stages[e.state.StageIndex]
}

func (e *execution) finishLoopIteration(
	ctx context.Context,
	turn run.Turn,
	consumedMessages uint32,
	output run.Payload,
) (run.Transition, error) {
	stage := e.stage()
	iteration := e.state.Child.Iteration
	satisfied, err := stage.loop.predicate(output)
	if err != nil {
		return run.Transition{}, err
	}
	if satisfied || !stage.loop.maxIterations.Allows(iteration, 1) {
		value, err := stage.loop.result(output, iteration, satisfied)
		if err != nil {
			return run.Transition{}, err
		}
		return e.finishStage(ctx, turn, consumedMessages, value)
	}
	if iteration == math.MaxUint64 {
		return run.Transition{}, run.ErrCounterExhausted
	}
	return e.startSingleChild(turn, consumedMessages, output, stage.children[0].binding, "", iteration+1)
}

func (e *execution) startFanout(ctx context.Context, turn run.Turn, consumedMessages uint32, input run.Payload) (run.Transition, error) {
	stage := e.stage()
	source, err := stage.prepareFanoutInput(ctx, input)
	if err != nil {
		if errors.Is(err, errMapMaxItemsExceeded) {
			return stepfail.Transition(consumedMessages, run.FailureKindContract, stage.failureCode(failureSuffixMaxItemsExceeded),
				"Map Stage "+stage.id+" input exceeds its configured maximum items")
		}
		return run.Transition{}, err
	}
	e.state.Fanout = &fanoutProgress{source: source}
	if e.state.StageIndex != 0 {
		e.state.Fanout.Input = input
	}
	return e.startFanoutWindow(ctx, turn, consumedMessages)
}

func (e *execution) startFanoutWindow(ctx context.Context, turn run.Turn, consumedMessages uint32) (run.Transition, error) {
	stage, progress := e.stage(), e.state.Fanout
	start := len(progress.Completed)
	width, err := progress.source.windowLen(start, stage.fanout.windowSize)
	if err != nil {
		return run.Transition{}, err
	}
	if width == 0 {
		value, err := stage.fanout.complete(ctx, progress.source.value, progress.Completed)
		if err != nil {
			return run.Transition{}, err
		}
		return e.finishStage(ctx, turn, consumedMessages, value)
	}
	window := make([]child.Invocation, width)
	effects := make([]run.Effect, 0, width)
	for position := range window {
		index := uint32(start + position)
		spec, err := stage.fanoutSpec(ctx, progress.source, index)
		if err != nil {
			return run.Transition{}, fmt.Errorf("%s %q %s %d: %w", stage.kind, stage.id, stage.kind.fanoutMemberNoun(), index, err)
		}
		effect, err := run.NewChildStartEffect(spec)
		if err != nil {
			return run.Transition{}, err
		}
		window[position] = child.Pending()
		effects = append(effects, effect)
	}
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	progress.Window, progress.cursor = window, child.NewCursor(turn)
	return run.Yield(consumedMessages, effects)
}

func (e *execution) advanceFanout(ctx context.Context, turn run.Turn) (run.Transition, error) {
	batch := e.state.Fanout.batch(e.stage())
	for _, message := range turn.Messages.All {
		position, err := batch.Accept(message)
		if err != nil {
			return run.Transition{}, err
		}
		if position < 0 {
			return run.Transition{}, ErrInvalidProtocol
		}
	}
	consumed := uint32(turn.Messages.Len())
	if !batch.Drained() {
		return run.Yield(consumed, nil)
	}
	window := e.state.Fanout.Window
	start := uint32(len(e.state.Fanout.Completed))
	for index, invocation := range window {
		output, failure, err := e.stage().fanoutOutcome(start+uint32(index), invocation)
		if err != nil {
			return run.Transition{}, err
		}
		if failure != nil {
			return run.Fail(consumed, *failure)
		}
		e.state.Fanout.Completed = append(e.state.Fanout.Completed, output)
	}
	return e.startFanoutWindow(ctx, turn, consumed)
}

var _ run.Execution = (*execution)(nil)
