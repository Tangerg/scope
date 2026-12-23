package workflow

import (
	"context"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

type executionState struct {
	StageIndex uint32      `json:"stage_index" jsonwire:"required"`
	Input      run.Payload `json:"input,omitzero"`
	At         cursor      `json:"at,omitzero"`
	Children   child.Group `json:"children" jsonwire:"required"`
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

func (e *executionState) restore(ctx context.Context, definition *definition, point run.RestorePoint) (err error) {
	stage, input := definition.stages[e.StageIndex], point.Input
	if e.Input.Valid() {
		input = e.Input
	}
	if e.batch, err = stage.open(e.At, input); err != nil {
		return err
	}
	if err = e.Children.Bind(ctx, point.Process, func(position int) (run.ChildKey, error) {
		return stage.childKey(e.batch.members[position])
	}); err != nil {
		return err
	}
	for position, invocation := range e.Children.All() {
		if invocation.Done() {
			e.settle(position)
		}
	}
	return nil
}
