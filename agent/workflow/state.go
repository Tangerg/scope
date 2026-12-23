package workflow

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

type executionState struct {
	StageIndex uint32      `json:"stage_index" jsonwire:"required"`
	Input      run.Payload `json:"input,omitzero"`
	At         cursor      `json:"at,omitzero"`
	Children   child.Group `json:"children"`
	Winner     *uint32     `json:"winner,omitzero"`

	batch  batch
	failed bool
}

func (e *executionState) accept(message run.Message) bool {
	if _, receipt := message.(run.Completion); receipt {
		return e.Winner != nil
	}
	position := e.Children.Accept(message)
	if position < 0 {
		return false
	}
	e.settle(position)
	return true
}

func (e *executionState) settle(position int) {
	completed := e.completed(position)
	switch e.batch.need {
	case needEveryOutput:
		e.failed = e.failed || !completed
	case needFirstOutput:
		if completed && e.Winner == nil {
			e.Winner = new(uint32(position))
		}
	}
}

func (e *executionState) completed(position int) bool {
	return e.Children.Member(position).Termination().Status() == run.StatusCompleted
}

func (e *executionState) result(position int) AttemptResult[run.Payload] {
	invocation := e.Children.Member(position)
	return AttemptResult[run.Payload]{Input: e.batch.members[position].input, Termination: invocation.Termination(), Rejection: invocation.Rejection()}
}

func (e *executionState) refillable() bool {
	return !e.failed && e.Winner == nil && e.Children.Open() < e.batch.maxConcurrency && e.Children.Len() < len(e.batch.members)
}

func (e *executionState) restore(ctx context.Context, definition *definition, point run.RestorePoint) error {
	if uint64(e.StageIndex) >= uint64(len(definition.stages)) {
		return fmt.Errorf("%w: stage index %d is out of range", ErrInvalidExecutionState, e.StageIndex)
	}
	stage := definition.stages[e.StageIndex]
	input, err := e.stageInput(stage, point.Input)
	if err != nil {
		return err
	}
	if e.batch, err = stage.visit(e.At, input); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
	}
	if e.Children.Len() > len(e.batch.members) {
		return fmt.Errorf("%w: %d children answer for %d members", ErrInvalidExecutionState, e.Children.Len(), len(e.batch.members))
	}
	winner := e.Winner
	if winner != nil && (e.batch.need != needFirstOutput || uint64(*winner) >= uint64(e.Children.Len()) || !e.completed(int(*winner))) {
		return fmt.Errorf("%w: child %d did not win", ErrInvalidExecutionState, *winner)
	}
	if winner == nil {
		if err := awaited.None(point, ErrInvalidExecutionState); err != nil {
			return err
		}
	}
	if err := e.Children.Bind(ctx, point.Process(), func(position int) (run.ChildKey, error) {
		return stage.childKey(e.batch.members[position])
	}); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
	}
	for position, invocation := range e.Children.All() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !invocation.Done() {
			continue
		}
		e.settle(position)
		output, completed := invocation.Termination().Output()
		if !completed {
			continue
		}
		if _, err := output.CheckedAgainst(e.batch.members[position].child.Program.Descriptor().OutputSchema()); err != nil {
			return fmt.Errorf("%w: child output: %w", ErrInvalidExecutionState, err)
		}
	}
	if e.Winner != winner {
		return fmt.Errorf("%w: child %d completed first and did not win", ErrInvalidExecutionState, *e.Winner)
	}
	if open := e.Children.Open(); open == 0 || open > e.batch.maxConcurrency || e.refillable() {
		return fmt.Errorf("%w: %d open children of a batch that runs %d", ErrInvalidExecutionState, open, e.batch.maxConcurrency)
	}
	return nil
}

func (e *executionState) stageInput(stage Stage, process run.Payload) (run.Payload, error) {
	if e.Input.Valid() != (stage.retainsInput && e.StageIndex > 0) {
		return run.Payload{}, fmt.Errorf("%w: only a later Stage that reads its input again retains it", ErrInvalidExecutionState)
	}
	if !e.Input.Valid() {
		return process, nil
	}
	input, err := e.Input.CheckedAgainst(stage.shape.InputSchema)
	if err != nil {
		return run.Payload{}, fmt.Errorf("%w: stage input: %w", ErrInvalidExecutionState, err)
	}
	return input, nil
}
