package workflow

import (
	"context"
	"fmt"
	"strconv"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

// executionState runs at most one kind of child progress for its current
// Stage. Each variant carries only its own facts, so no single-child
// coordinate can survive into fan-out progress or outlive its child.
type executionState struct {
	StageIndex uint32 `json:"stage_index" jsonwire:"required"`
	// CurrentValue belongs to a ready or fan-out Stage. A single child owns its input.
	CurrentValue run.Payload     `json:"current_value,omitzero"`
	Child        *singleChild    `json:"child,omitzero"`
	Fanout       *fanoutProgress `json:"fanout,omitzero"`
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
	Window    []child.Invocation `json:"window"`
	Completed []run.Payload      `json:"completed,omitempty"`
	source    *fanoutInput
}

func (f *fanoutProgress) batch() child.Batch {
	return child.Batch{Size: len(f.Window), At: func(index int) *child.Invocation { return &f.Window[index] }}
}

func (e executionState) validate(ctx context.Context, definition *definition) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// The Runtime never restores a completed Execution, so a restorable state
	// always names a Stage that has yet to finish.
	if uint64(e.StageIndex) >= uint64(len(definition.stages)) {
		return fmt.Errorf("%w: stage index %d is not a pending Stage", ErrInvalidExecutionState, e.StageIndex)
	}
	stage := definition.stages[e.StageIndex]
	if e.Child != nil {
		if e.CurrentValue.Valid() || e.Fanout != nil {
			return fmt.Errorf("%w: pending child retains other stage progress", ErrInvalidExecutionState)
		}
		return e.Child.validate(stage)
	}
	if err := stage.inputSchema.Validate(e.CurrentValue.JSON()); err != nil {
		return fmt.Errorf("%w: current value does not satisfy current Stage: %w", ErrInvalidExecutionState, err)
	}
	if e.Fanout != nil {
		return e.restoreFanout(ctx, stage)
	}
	return nil
}

func (s singleChild) validate(stage Stage) error {
	if !s.belongsTo(stage) {
		return fmt.Errorf("%w: single-child progress does not match its Stage", ErrInvalidExecutionState)
	}
	if err := s.Invocation.ValidateSingle(func() (run.ChildKey, error) { return singleChildKey(stage, s.Case, s.Iteration) }); err != nil {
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

func (e executionState) restoreFanout(ctx context.Context, stage Stage) error {
	if stage.kind != StageKindFork && stage.kind != StageKindMap {
		return fmt.Errorf("%w: fan-out progress requires a fork or map stage", ErrInvalidExecutionState)
	}
	source, err := stage.prepareFanoutInput(ctx, e.CurrentValue)
	if err != nil {
		return fmt.Errorf("%w: fan-out input: %w", ErrInvalidExecutionState, err)
	}
	start := len(e.Fanout.Completed)
	width, err := source.windowLen(start, stage.fanout.windowSize)
	if err != nil || width == 0 || width != len(e.Fanout.Window) {
		return fmt.Errorf("%w: active fan-out window does not match source boundaries", ErrInvalidExecutionState)
	}
	if _, err := e.Fanout.batch().Parent(ctx, func(position int) (run.ChildKey, error) {
		_, key, err := stage.fanoutChild(uint32(start + position))
		return key, err
	}); err != nil {
		return fmt.Errorf("%w: active fan-out window: %w", ErrInvalidExecutionState, err)
	}
	schema := stage.children[0].binding.Program.Descriptor().OutputSchema()
	waiting := false
	for index, invocation := range e.Fanout.Window {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !invocation.Done() {
			waiting = true
		}
		if invocation.Termination == nil {
			continue
		}
		if output, completed := invocation.Termination.Output(); completed {
			if err := schema.Validate(output.JSON()); err != nil {
				return fmt.Errorf("%w: active fan-out output %d: %w", ErrInvalidExecutionState, index, err)
			}
		}
	}
	if !waiting {
		return fmt.Errorf("%w: restored fan-out window already drained", ErrInvalidExecutionState)
	}
	for index, output := range e.Fanout.Completed {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := schema.Validate(output.JSON()); err != nil {
			return fmt.Errorf("%w: completed fan-out output %d: %w", ErrInvalidExecutionState, index, err)
		}
	}
	e.Fanout.source = source
	return ctx.Err()
}

func (e executionState) snapshot() (run.ExecutionState, error) {
	return run.EncodeExecutionState(executionStateKind, e)
}
