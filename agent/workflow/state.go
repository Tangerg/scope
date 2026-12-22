package workflow

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

// executionState runs one kind of child progress for its current Stage. Each
// variant carries only its own facts, so no single-child coordinate can survive
// into fan-out progress or outlive its child.
type executionState struct {
	StageIndex uint32          `json:"stage_index" jsonwire:"required"`
	Child      *singleChild    `json:"child,omitzero"`
	Fanout     *fanoutProgress `json:"fanout,omitzero"`
}

// singleChild is the one child a Call, Switch, or Loop Stage runs. Case names
// the selected Switch case and Iteration counts Loop iterations from one; both
// name the child, so a restored child must match them.
type singleChild struct {
	Case       string           `json:"case,omitempty"`
	Iteration  uint64           `json:"iteration,omitzero"`
	Invocation child.Invocation `json:"invocation"`
}

// fanoutProgress is the active window of a Fork or Map Stage after the outputs
// of every earlier window, which also place the window in the source.
type fanoutProgress struct {
	// Input is what the previous Stage produced. The first Stage reads the
	// process input instead.
	Input     run.Payload        `json:"input,omitzero"`
	Window    []child.Invocation `json:"window"`
	Completed []run.Payload      `json:"completed,omitempty"`
	source    *fanoutInput
	cursor    child.Cursor
}

func (f *fanoutProgress) batch(stage Stage) child.Batch {
	return f.cursor.Batch(len(f.Window), func(index int) *child.Invocation { return &f.Window[index] }, func(position int) (run.ChildKey, error) {
		_, key, err := stage.fanoutChild(uint32(len(f.Completed) + position))
		return key, err
	})
}

func (f *fanoutProgress) restore(ctx context.Context, stage Stage, input run.Payload, point run.RestorePoint) error {
	if stage.kind != StageKindFork && stage.kind != StageKindMap {
		return fmt.Errorf("%w: fan-out progress requires a fork or map stage", ErrInvalidExecutionState)
	}
	source, err := stage.prepareFanoutInput(ctx, input)
	if err != nil {
		return fmt.Errorf("%w: fan-out input: %w", ErrInvalidExecutionState, err)
	}
	f.source = source
	width, err := source.windowLen(len(f.Completed), stage.fanout.windowSize)
	if err != nil || width == 0 || width != len(f.Window) {
		return fmt.Errorf("%w: active fan-out window does not match source boundaries", ErrInvalidExecutionState)
	}
	batch := f.batch(stage)
	if _, err := batch.Restore(ctx, point); err != nil {
		return fmt.Errorf("%w: active fan-out window: %w", ErrInvalidExecutionState, err)
	}
	if batch.Drained() {
		return fmt.Errorf("%w: restored fan-out window already drained", ErrInvalidExecutionState)
	}
	outputs := slices.Clone(f.Completed)
	for _, invocation := range f.Window {
		if output, completed := invocation.Termination().Output(); completed {
			outputs = append(outputs, output)
		}
	}
	schema := stage.children[0].binding.Program.Descriptor().OutputSchema()
	for _, output := range outputs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := output.CheckedAgainst(schema); err != nil {
			return fmt.Errorf("%w: fan-out output: %w", ErrInvalidExecutionState, err)
		}
	}
	return nil
}

func (e *executionState) restore(ctx context.Context, definition *definition, point run.RestorePoint) error {
	// The Runtime never restores a completed Execution, so a restorable state
	// always names a Stage that has yet to finish.
	if uint64(e.StageIndex) >= uint64(len(definition.stages)) {
		return fmt.Errorf("%w: stage index %d is not a pending Stage", ErrInvalidExecutionState, e.StageIndex)
	}
	stage := definition.stages[e.StageIndex]
	if !jsonwire.ExactlyOne(e.Child != nil, e.Fanout != nil) {
		return fmt.Errorf("%w: a pending Stage has exactly one kind of child progress", ErrInvalidExecutionState)
	}
	if e.Child != nil {
		return e.Child.restore(stage, point)
	}
	if e.StageIndex == 0 {
		if e.Fanout.Input.Valid() {
			return fmt.Errorf("%w: the first Stage repeats the process input", ErrInvalidExecutionState)
		}
		return e.Fanout.restore(ctx, stage, point.Input, point)
	}
	input, err := e.Fanout.Input.CheckedAgainst(stage.inputSchema)
	if err != nil {
		return fmt.Errorf("%w: fan-out input does not satisfy its Stage: %w", ErrInvalidExecutionState, err)
	}
	e.Fanout.Input = input
	return e.Fanout.restore(ctx, stage, input, point)
}

func (s *singleChild) restore(stage Stage, point run.RestorePoint) error {
	if !s.belongsTo(stage) {
		return fmt.Errorf("%w: single-child progress does not match its Stage", ErrInvalidExecutionState)
	}
	key, err := singleChildKey(stage, s.Case, s.Iteration)
	if err != nil {
		return fmt.Errorf("%w: child key: %w", ErrInvalidExecutionState, err)
	}
	if err = s.Invocation.RestoreSingle(point, key); err != nil {
		return fmt.Errorf("%w: single child: %w", ErrInvalidExecutionState, err)
	}
	return nil
}

func (s singleChild) belongsTo(stage Stage) bool {
	switch stage.kind {
	case StageKindCall:
		return s.Case == "" && s.Iteration == 0
	case StageKindSwitch:
		_, found := stage.caseBinding(s.Case)
		return found && s.Iteration == 0
	case StageKindLoop:
		return s.Case == "" && s.Iteration > 0 && stage.loop.maxIterations.Allows(s.Iteration)
	default:
		return false
	}
}

func singleChildKey(stage Stage, caseID string, iteration uint64) (run.ChildKey, error) {
	return workflowChildKey(singleBindingIdentityKind, stage.id, caseID, strconv.FormatUint(iteration, 10))
}

func (e executionState) snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(executionStateKind, e)
}
